"""Validate and probe the bridge's RTSP streams, on this host or the bridge's."""

import asyncio
from base64 import b64encode
import hashlib
import hmac
import ipaddress
import re
from urllib.parse import unquote, urlsplit

_STREAM_NAME = re.compile(r"[A-Za-z0-9_-]+\Z")
_PRIVATE_NETWORKS = tuple(ipaddress.ip_network(item) for item in
                          ("10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16"))


# The bridge's port unless its status gives another (--rtsp-listen).
DEFAULT_RTSP_PORT = 8554

# Readers off the bridge's loopback give this user and a password derived from
# the bridge's API token (manager.RTSPPassword in Go).
RTSP_USER = "netvue"


def rtsp_password(api_token: str) -> str:
    return hmac.new(api_token.encode(), b"netvue-bridge rtsp", hashlib.sha256).hexdigest()[:32]


def stream_url_from_name(name: str, host: str = "127.0.0.1", password: str = "",
                         port: int = DEFAULT_RTSP_PORT) -> str:
    if not _STREAM_NAME.fullmatch(name):
        raise ValueError("Invalid RTSP stream name")
    if ":" in host:
        host = f"[{host}]"
    credentials = f"{RTSP_USER}:{password}@" if password else ""
    return f"rtsp://{credentials}{host}:{port}/{name}"


def stream_name_for_host(host: str) -> str:
    """Stream of a camera whose serial number is not known yet."""
    address = validate_host(host)
    return "netvue_" + address.replace(".", "_")


def stream_name_for_serial(serial: str) -> str | None:
    """Stream of a camera, named after its serial number; None if it cannot be."""
    name = "netvue_" + re.sub(r"[^a-z0-9]+", "_", serial.lower()).strip("_")
    # "_sd" ends the bridge's sub-stream names.
    return name if 7 < len(name) <= 100 and not name.endswith("_sd") else None


def validate_host(value: str) -> str:
    address = ipaddress.IPv4Address(value)
    if not any(address in network for network in _PRIVATE_NETWORKS):
        raise ValueError("Camera address must be RFC1918 IPv4")
    return str(address)


def validate_stream_url(value: str) -> str:
    if not isinstance(value, str):
        raise ValueError("Invalid RTSP URL")
    try:
        parts = urlsplit(value)
        port = parts.port
    except ValueError as exc:
        raise ValueError("Invalid RTSP URL") from exc
    if (parts.scheme != "rtsp" or not parts.hostname or not port
            or parts.username not in (None, RTSP_USER)
            or not parts.path.startswith("/")
            or not _STREAM_NAME.fullmatch(parts.path[1:])
            or parts.query or parts.fragment):
        raise ValueError("RTSP must use a bridge endpoint and stream name")
    return value


async def async_probe_stream(url: str) -> bool:
    validate_stream_url(url)
    parts = urlsplit(url)
    authorization = ""
    if parts.password:
        token = b64encode(f"{RTSP_USER}:{unquote(parts.password)}".encode()).decode()
        authorization = f"Authorization: Basic {token}\r\n"
    # The request line never carries the credentials.
    target = url.replace(f"{parts.netloc}", parts.netloc.rpartition("@")[2], 1)
    writer = None
    try:
        async with asyncio.timeout(4):
            reader, writer = await asyncio.open_connection(parts.hostname, parts.port, limit=16384)
            writer.write(f"DESCRIBE {target} RTSP/1.0\r\nCSeq: 1\r\n{authorization}"
                         "Accept: application/sdp\r\n\r\n".encode("ascii"))
            await writer.drain()
            header = await reader.readuntil(b"\r\n\r\n")
            lines = header.split(b"\r\n")
            if not re.fullmatch(rb"RTSP/1\.[01] 200(?: .*)?", lines[0]):
                return False
            headers: dict[bytes, bytes] = {}
            for line in lines[1:]:
                if b":" in line:
                    name, value = line.split(b":", 1)
                    headers[name.strip().lower()] = value.strip()
            if b"application/sdp" not in headers.get(b"content-type", b"").lower():
                return False
            length = int(headers.get(b"content-length", b"0"))
            if not 0 < length <= 16384:
                return False
            sdp = await reader.readexactly(length)
            return bool(re.search(rb"(?im)^a=rtpmap:\d+\s+H264/\d+", sdp))
    except (OSError, TimeoutError, ValueError, asyncio.IncompleteReadError,
            asyncio.LimitOverrunError):
        return False
    finally:
        if writer is not None:
            writer.close()
            try:
                await writer.wait_closed()
            except OSError:
                pass
