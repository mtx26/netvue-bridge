package cloud

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"
)

// AWS IoT's data plane service, which the STS credentials may call.
const iotService = "iotdata"

// signRequest signs a shadow request with SigV4, as the AWS libraries do:
// host, date and security token are signed headers.
func signRequest(request *http.Request, body []byte, credentials Credentials, region string, now time.Time) {
	stamp := now.UTC().Format("20060102T150405Z")
	request.Header.Set("x-amz-date", stamp)
	request.Header.Set("x-amz-security-token", credentials.SessionToken)
	const signed = "host;x-amz-date;x-amz-security-token"
	payload := sha256.Sum256(body)
	canonical := strings.Join([]string{
		request.Method, request.URL.EscapedPath(), request.URL.RawQuery,
		"host:" + request.URL.Host + "\nx-amz-date:" + stamp + "\nx-amz-security-token:" + credentials.SessionToken + "\n",
		signed, hex.EncodeToString(payload[:]),
	}, "\n")
	scope, signature := sign(canonical, credentials, region, stamp)
	request.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+credentials.AccessKeyID+"/"+scope+
		", SignedHeaders="+signed+", Signature="+signature)
}

// presignURL is the MQTT WebSocket URL, signed in its query on the host
// alone. The security token goes after the signature, unsigned, as the app
// sends it; the host is signed without :443, which the cloud accepts (Real).
func presignURL(host string, credentials Credentials, region string, now time.Time) string {
	stamp := now.UTC().Format("20060102T150405Z")
	scope := stamp[:8] + "/" + region + "/" + iotService + "/aws4_request"
	// Sorted by name, as SigV4's canonical query requires.
	query := "X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=" + awsEscape(credentials.AccessKeyID+"/"+scope) +
		"&X-Amz-Date=" + stamp + "&X-Amz-SignedHeaders=host"
	empty := sha256.Sum256(nil)
	canonical := strings.Join([]string{"GET", "/mqtt", query, "host:" + host + "\n", "host",
		hex.EncodeToString(empty[:])}, "\n")
	_, signature := sign(canonical, credentials, region, stamp)
	return "wss://" + host + "/mqtt?" + query + "&X-Amz-Signature=" + signature +
		"&X-Amz-Security-Token=" + awsEscape(credentials.SessionToken)
}

// sign derives the day's key and signs the canonical request.
func sign(canonical string, credentials Credentials, region, stamp string) (string, string) {
	day := stamp[:8]
	scope := day + "/" + region + "/" + iotService + "/aws4_request"
	hash := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + stamp + "\n" + scope + "\n" + hex.EncodeToString(hash[:])
	key := []byte("AWS4" + credentials.SecretAccessKey)
	for _, part := range []string{day, region, iotService, "aws4_request", toSign} {
		mac := hmac.New(sha256.New, key)
		mac.Write([]byte(part))
		key = mac.Sum(nil)
	}
	return scope, hex.EncodeToString(key)
}

// awsEscape percent-encodes all but the unreserved characters (RFC 3986).
func awsEscape(text string) string {
	var escaped strings.Builder
	for _, b := range []byte(text) {
		if 'A' <= b && b <= 'Z' || 'a' <= b && b <= 'z' || '0' <= b && b <= '9' || strings.IndexByte("-_.~", b) >= 0 {
			escaped.WriteByte(b)
		} else {
			escaped.WriteString("%" + strings.ToUpper(hex.EncodeToString([]byte{b})))
		}
	}
	return escaped.String()
}
