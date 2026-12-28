"""Image channels (#28): what main, a version tag or another ref publishes."""

import json
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

from scripts.ci.image_tags import image_tags

ROOT = Path(__file__).resolve().parents[1]


def git(repo: Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=repo, check=True, capture_output=True,
                          text=True).stdout.strip()


class ImageTagsTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.repo = Path(directory.name)
        git(self.repo, "init", "-q")
        manifest = self.repo / "custom_components/netvue_bridge/manifest.json"
        manifest.parent.mkdir(parents=True)
        manifest.write_text(json.dumps({"version": "0.22.0"}))
        git(self.repo, "add", ".")
        commit = ("-c", "user.name=test", "-c", "user.email=test@example.invalid", "commit", "-qm")
        git(self.repo, *commit, "main")
        self.main = git(self.repo, "rev-parse", "HEAD")
        git(self.repo, "update-ref", "refs/remotes/origin/main", self.main)
        git(self.repo, "checkout", "-qb", "other")
        git(self.repo, *commit, "off main", "--allow-empty")
        self.other = git(self.repo, "rev-parse", "HEAD")

    def tags(self, ref: str, sha: str | None = None):
        return image_tags(ref, sha or self.main, self.repo)

    def test_main_publishes_the_development_channel(self):
        self.assertEqual(self.tags("refs/heads/main"), (self.main, ["edge"]))

    def test_a_version_tag_on_main_publishes_the_stable_channel(self):
        git(self.repo, "tag", "v0.22.0", self.main)
        git(self.repo, "tag", "v0.9.0", self.main)
        self.assertEqual(self.tags("refs/tags/v0.22.0"), ("0.22.0", ["0.22.0", "latest"]))

    def test_an_older_version_never_takes_latest_back(self):
        git(self.repo, "tag", "v0.22.0", self.main)
        git(self.repo, "tag", "v0.23.0", self.other)
        self.assertEqual(self.tags("refs/tags/v0.22.0"), ("0.22.0", ["0.22.0"]))

    def test_other_refs_publish_nothing(self):
        for ref, sha in (
            ("refs/tags/v0.22", None), ("refs/tags/0.22.0", None), ("refs/tags/v0.22.0-rc1", None),
            ("refs/tags/v00.22.0", None),
            # Not the manifest's version.
            ("refs/tags/v0.21.0", None),
            # A tag off main.
            ("refs/tags/v0.22.0", self.other),
            ("refs/pull/1/merge", None), ("refs/heads/feature", None),
        ):
            with self.subTest(ref=ref), self.assertRaises(ValueError):
                self.tags(ref, sha)
        with self.assertRaises(ValueError):
            self.tags("refs/heads/main", "main")


class PublishWorkflowTest(unittest.TestCase):
    def setUp(self):
        self.workflow = yaml.safe_load((ROOT / ".github/workflows/ci.yml").read_text())
        self.jobs = self.workflow["jobs"]

    def test_main_and_version_tags_trigger_the_workflow(self):
        push = self.workflow[True]["push"]  # YAML 1.1 reads the key `on` as true
        self.assertEqual((push["branches"], push["tags"]), (["main"], ["v*"]))
        self.assertIn("github.ref == 'refs/heads/main'", self.jobs["publish"]["if"])

    def test_publish_waits_for_every_test_and_never_runs_for_a_pull_request(self):
        publish = self.jobs["publish"]
        self.assertEqual(set(publish["needs"]), {"changes", "diagrams", "go", "ha", "validate", "integration", "e2e", "bench",
                                                 "docker"})
        # HACS and hassfest block the release too.
        self.assertEqual(self.jobs["validate"]["uses"], "./.github/workflows/validate.yml")
        self.assertIn("github.event_name == 'push'", publish["if"])
        self.assertEqual(publish["permissions"], {"contents": "read", "packages": "write"})

    def test_publish_tags_the_images_started_on_each_architecture(self):
        # Each runner builds its architecture natively, pushes it by digest and
        # starts the pulled image (#16); publish rebuilds nothing.
        docker = self.jobs["docker"]
        self.assertEqual([(m["arch"], m["runner"]) for m in docker["strategy"]["matrix"]["include"]],
                         [("amd64", "ubuntu-latest"), ("arm64", "ubuntu-24.04-arm")])
        built = "\n".join(step.get("run", "") for step in docker["steps"])
        self.assertIn("push-by-digest=true", built)
        self.assertIn('docker pull "$IMAGE@$digest"', built)
        published = "\n".join(step.get("run", "") for step in self.jobs["publish"]["steps"])
        self.assertIn("imagetools create", published)
        self.assertNotIn("buildx build", published)

    def test_ci_result_fails_with_any_job(self):
        # The check required before a merge: a job missing from its needs
        # could fail without blocking the merge.
        result = self.jobs["result"]
        self.assertEqual(result["name"], "CI result")
        self.assertEqual(set(result["needs"]), set(self.jobs) - {"result"})
        self.assertEqual(result["if"], "always()")

    def run_step(self, job: str, name: str, env: dict[str, str]) -> subprocess.CompletedProcess:
        script = next(step["run"] for step in self.jobs[job]["steps"] if step.get("name") == name)
        return subprocess.run(["bash", "--noprofile", "--norc", "-eo", "pipefail", "-c", script],
                              env={**os.environ, **env}, capture_output=True, text=True)

    def scope(self, changed: str, event: str = "pull_request", grep_status: int | None = None) -> str:
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        temp = Path(directory.name)
        fake = temp / "bin"
        fake.mkdir()
        (temp / "diff").write_text(changed)
        (fake / "git").write_text(f'#!/bin/sh\nexec cat "{temp / "diff"}"\n')
        (fake / "git").chmod(0o755)
        if grep_status is not None:
            (fake / "grep").write_text(f"#!/bin/sh\nexit {grep_status}\n")
            (fake / "grep").chmod(0o755)
        output = temp / "output"
        done = self.run_step("changes", "Scope", {
            "PATH": f"{fake}:{os.environ['PATH']}", "GITHUB_OUTPUT": str(output),
            "GITHUB_EVENT_NAME": event, "BASE_SHA": "base", "GITHUB_SHA": "head",
            "RUNNER_TEMP": str(temp),
        })
        self.assertEqual(done.returncode, 0, done.stderr)
        return output.read_text()

    def test_changes_skips_the_heavy_jobs_only_for_a_documentation_pr(self):
        # A long list used to kill its writer (SIGPIPE) and read as "docs only":
        # a code PR then merged untested.
        long_list = "cmd/netvue-bridge/main.go\n" + "".join(f"docs/page{i}.md\n" for i in range(12000))
        for _ in range(5):
            self.assertEqual(self.scope(long_list), "run_heavy=true\n")
        self.assertEqual(self.scope("docs/testing.md\nREADME.md\ndocs/uml/x.md\n"), "run_heavy=false\n")
        # The model sync tests read docs/model.
        self.assertEqual(self.scope("docs/testing.md\ndocs/model/data.md\n"), "run_heavy=true\n")
        self.assertEqual(self.scope(""), "run_heavy=true\n")
        self.assertEqual(self.scope("docs/testing.md\n", grep_status=2), "run_heavy=true\n")
        self.assertEqual(self.scope("docs/testing.md\n", event="push"), "run_heavy=true\n")

    def test_ci_result_allows_only_the_expected_skips(self):
        def needs(run_heavy: str | None, **results: str) -> str:
            context = {job: {"result": results.get(job, "success"), "outputs": {}}
                       for job in self.jobs["result"]["needs"]}
            if run_heavy is not None:
                context["changes"]["outputs"]["run_heavy"] = run_heavy
            return json.dumps(context)

        docs_only = dict.fromkeys(["go", "ha", "build", "integration", "e2e", "bench-image", "bench", "docker", "publish",
                                   "release"],
                                  "skipped")
        for case, context, passes in (
            ("docs-only PR", needs("false", **docs_only), True),
            ("code PR", needs("true", publish="skipped", release="skipped"), True),
            ("push to main", needs("true", release="skipped"), True),
            ("code PR without its tests", needs("true", **docs_only), False),
            ("docs-only PR without Validate", needs("false", validate="skipped", **docs_only), False),
            ("no scope", needs(None, **docs_only), False),
            ("failed publish", needs("true", publish="failure", release="skipped"), False),
            ("cancelled tests", needs("true", go="cancelled", publish="skipped", release="skipped"), False),
        ):
            with self.subTest(case):
                done = self.run_step("result", "Every job succeeded or was allowed to skip", {"NEEDS": context})
                self.assertEqual(done.returncode == 0, passes, done.stdout + done.stderr)

    def test_the_release_follows_a_published_version_tag(self):
        release = self.jobs["release"]
        self.assertEqual(release["needs"], "publish")
        self.assertIn("startsWith(github.ref, 'refs/tags/v')", release["if"])
        self.assertEqual(release["permissions"], {"contents": "write"})


class HomeAssistantAppTest(unittest.TestCase):
    def test_the_app_builds_the_image_of_its_own_version(self):
        # The Supervisor passes the app's version as BUILD_VERSION, the tag of
        # the stable image (#17, #28): both rise with the integration.
        app = ROOT / "deployment/home-assistant-app/netvue_bridge"
        config = yaml.safe_load((app / "config.yaml").read_text())
        manifest = json.loads((ROOT / "custom_components/netvue_bridge/manifest.json").read_text())
        self.assertEqual(config["version"], manifest["version"])
        self.assertIn("FROM ghcr.io/mtx26/netvue-bridge-go:${BUILD_VERSION}", (app / "Dockerfile").read_text())
        self.assertTrue(config["host_network"])
        self.assertEqual(config["environment"], {"NETVUE_CAMERAS_FILE": "/data/cameras.json", "NETVUE_MDNS": "0"})

    def test_the_app_announces_the_bridge_to_the_integration(self):
        # The Supervisor refuses a service missing from `discovery`, and Home
        # Assistant starts the flow of the integration of that name (#154).
        app = ROOT / "deployment/home-assistant-app/netvue_bridge"
        config = yaml.safe_load((app / "config.yaml").read_text())
        manifest = json.loads((ROOT / "custom_components/netvue_bridge/manifest.json").read_text())
        self.assertEqual(config["discovery"], [manifest["domain"]])
        self.assertIn(f'"service": "{manifest["domain"]}"',
                      (ROOT / "cmd/netvue-bridge/main.go").read_text())
        self.assertIn("(/netvue-bridge announce &)", (app / "run.sh").read_text())

    def test_each_option_is_read_and_named_in_both_languages(self):
        # The app's UI stays bilingual; run.sh reads every option (#105).
        app = ROOT / "deployment/home-assistant-app/netvue_bridge"
        config = yaml.safe_load((app / "config.yaml").read_text())
        schema = set(config["schema"])
        self.assertEqual(set(config["options"]), schema - {"api_token"})
        self.assertTrue(config["schema"]["api_token"].endswith("?"))
        run = (app / "run.sh").read_text()
        for language in ("en", "fr"):
            names = yaml.safe_load((app / f"translations/{language}.yaml").read_text())["configuration"]
            self.assertEqual(set(names), schema, language)
            for key, text in names.items():
                self.assertTrue(text["name"] and text["description"], (language, key))
        for key in schema:
            self.assertRegex(run, rf"\$\((value|text) {key}\)", key)

    def test_ci_builds_and_starts_the_app_on_each_architecture(self):
        # The app depends on the base image's sh, chown and setpriv (#17).
        workflow = yaml.safe_load((ROOT / ".github/workflows/ci.yml").read_text())
        steps = "\n".join(step.get("run", "") for step in workflow["jobs"]["docker"]["steps"])
        self.assertIn("deployment/home-assistant-app/netvue_bridge", steps)
        self.assertIn("--env NETVUE_CAMERAS_FILE=/data/cameras.json", steps)
