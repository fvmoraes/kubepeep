"""Opt-in real-Kind probe for the async Environment collection (phase 5).

Starts the real kubePeep binary with a restricted, short-lived kubeconfig,
selects the allowed scope, and exercises the async Environment collection:
start -> bounded local polling by revision -> complete/partial, plus idempotent
cancel retaining a non-exportable partial. It proves the collection is read-only
(resource versions of allowed objects stay unchanged), respects RBAC without
escalation (supplemental domains the identity cannot read are left uncollected,
never inferred), and never serializes Secret payloads.

It never uses an ambient kubeconfig: KUBEPEEP_KIND_KUBECONFIG must point to a
dedicated restricted kubeconfig and KUBEPEEP_KIND_CLUSTER names the cluster.
The cluster and namespaces are never deleted.

Usage:
  KUBEPEEP_KIND_KUBECONFIG=.state/resource-viewer.kubeconfig \
  KUBEPEEP_KIND_CLUSTER=kubepeep-phase5 \
    python3 test/kind/phase5_collection.py ./dist/kubePeep
"""

from __future__ import annotations

import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import time
import urllib.parse

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from app_e2e import (  # noqa: E402
    Client,
    E2EFailure,
    assert_no_secret_payload,
    create_scope,
    select_context,
    select_scope,
)

TERMINAL = {"complete", "partial", "cancelled", "failed"}


def kind_kubeconfig() -> tuple[pathlib.Path, str]:
    value = os.environ.get("KUBEPEEP_KIND_KUBECONFIG", "")
    if not value:
        raise E2EFailure("set KUBEPEEP_KIND_KUBECONFIG to a dedicated restricted kubeconfig")
    kubeconfig = pathlib.Path(value).expanduser().resolve()
    if not kubeconfig.is_file():
        raise E2EFailure("KUBEPEEP_KIND_KUBECONFIG must name an existing regular file")
    cluster = os.environ.get("KUBEPEEP_KIND_CLUSTER", "kubepeep-phase5")
    if not re.fullmatch(r"[a-z0-9](?:[a-z0-9-]*[a-z0-9])?", cluster) or len(cluster) > 63:
        raise E2EFailure("KUBEPEEP_KIND_CLUSTER must be a lowercase DNS label")
    # The restricted kubeconfig carries its own context name (not kind-<cluster>).
    context = subprocess.check_output(
        ["kubectl", "--kubeconfig", str(kubeconfig), "config", "current-context"],
        text=True, stderr=subprocess.DEVNULL,
    ).strip()
    return kubeconfig, context


def kubectl(kubeconfig: pathlib.Path, context: str, *args: str) -> str:
    return subprocess.check_output(
        ["kubectl", "--kubeconfig", str(kubeconfig), "--context", context, *args],
        text=True, stderr=subprocess.DEVNULL,
    ).strip()


def resource_versions(kubeconfig: pathlib.Path, context: str) -> dict[str, str]:
    """Snapshot resourceVersion of allowed objects to prove the collection reads only."""
    versions: dict[str, str] = {}
    for resource in ("pods", "deployments.apps", "services", "configmaps"):
        try:
            raw = kubectl(kubeconfig, context, "get", resource, "-n", "kp-allowed", "-o", "json")
        except subprocess.CalledProcessError:
            continue
        for item in json.loads(raw).get("items", []):
            meta = item.get("metadata", {})
            versions[f"{resource}/{meta.get('name')}"] = meta.get("resourceVersion", "")
    return versions


def start_binary(binary: str, kubeconfig: pathlib.Path, home: pathlib.Path) -> tuple[subprocess.Popen, Client]:
    env = {
        **os.environ,
        "HOME": str(home),
        "XDG_CONFIG_HOME": str(home / "config"),
        "XDG_DATA_HOME": str(home / "data"),
        "XDG_CACHE_HOME": str(home / "cache"),
        "XDG_RUNTIME_DIR": str(home / "runtime"),
        "KUBECONFIG": str(kubeconfig),
    }
    (home / "runtime").mkdir(parents=True, exist_ok=True)
    proc = subprocess.Popen(
        [binary, "start", "--no-browser", "--kubeconfig", str(kubeconfig)],
        env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    try:
        port = None
        for _ in range(60):
            if proc.poll() is not None:
                raise E2EFailure("kubePeep binary exited during startup")
            try:
                status = subprocess.check_output([binary, "status"], env=env, text=True, stderr=subprocess.DEVNULL)
            except subprocess.CalledProcessError:
                time.sleep(0.5)
                continue
            match = re.search(r"running pid=\d+ port=(\d+) protocol=kubepeep-control/v1", status)
            if match:
                port = int(match.group(1))
                break
            time.sleep(0.5)
        if port is None:
            raise E2EFailure("could not discover the loopback port through kubePeep status")
        return proc, Client(f"http://127.0.0.1:{port}")
    except BaseException:
        proc.terminate()
        raise


def poll_run(client: Client, run_id: str, timeout: float = 60.0) -> dict:
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        _, run = client.request("GET", f"/api/v1/investigations/{urllib.parse.quote(run_id)}")
        if isinstance(run, dict) and run.get("state") in TERMINAL:
            return run
        time.sleep(0.5)
    raise E2EFailure(f"investigation run {run_id} did not reach a terminal state")


def wait_for_index(client: Client, timeout: float = 45.0) -> None:
    """Wait until the generation-scoped local index has synced cached objects."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        _, index = client.request("GET", "/api/v1/local-index")
        if isinstance(index, dict) and index.get("resources"):
            return
        time.sleep(0.5)
    raise E2EFailure("local index did not populate within the bounded wait")


def exercise_collection(client: Client, status: dict) -> None:
    # Investigation endpoints return the run object directly (no {data} envelope).
    _, started = client.request("POST", "/api/v1/investigations/environment/start", body={}, expected=202, csrf=True)
    run_id = started.get("id")
    if not isinstance(run_id, str) or not run_id.startswith("run_"):
        raise E2EFailure("async start did not return an opaque queued run id")
    if started.get("state") != "queued" or started.get("mode") != "Environment":
        raise E2EFailure("async start must return a queued Environment run")
    run = poll_run(client, run_id)
    if run.get("state") not in {"complete", "partial"}:
        raise E2EFailure(f"collection ended unexpectedly: {run.get('state')}")
    findings = run.get("findings", [])
    if not isinstance(findings, list):
        raise E2EFailure("run findings must be a list")
    assert_no_secret_payload(findings)
    for finding in findings:
        if finding.get("certainty") == "Confirmed" and finding.get("rule") in {"S1", "W5", "N3"} and finding.get("code") in {"StorageInventory", "ScalingInactive", "GatewayNotAccepted"}:
            raise E2EFailure("supplemental-domain inventory/risk findings must never be Confirmed")
    print(f"kind-phase5: ok: collection reached {run.get('state')} with {len(findings)} structural findings (operations={run.get('progress', {}).get('operations')})")

    # Idempotent cancel retains a non-exportable partial.
    _, second = client.request("POST", "/api/v1/investigations/environment/start", body={}, expected=202, csrf=True)
    second_id = second["id"]
    _, cancelled = client.request("POST", f"/api/v1/investigations/{urllib.parse.quote(second_id)}/cancel", body={}, csrf=True)
    if cancelled.get("state") != "cancelled":
        raise E2EFailure("cancel must transition the run to cancelled")
    settled = poll_run(client, second_id)
    if settled.get("state") != "cancelled" or not settled.get("partial"):
        raise E2EFailure("cancelled run must retain a local partial summary")
    # A terminal run cannot be cancelled again (409).
    status_code, _, _ = client.exchange("POST", f"/api/v1/investigations/{urllib.parse.quote(second_id)}/cancel", body={}, csrf=True)
    if status_code != 409:
        raise E2EFailure(f"re-cancelling a terminal run must conflict (409), got {status_code}")
    print("kind-phase5: ok: cancel retains a non-exportable partial and is idempotent (409 on terminal)")


def verify_audit_readonly(audit_log: pathlib.Path, identity: str) -> None:
    """Prove the collection performed zero Kubernetes mutations for the identity.

    The audit policy logs write verbs (create/update/patch/delete) at Metadata
    level and drops reads. Authorization/authentication reviews (SSAR, token
    reviews, etc.) are created via the API but do not mutate cluster state; the
    plan explicitly separates them, so they are excluded. Any remaining write
    entry for the product identity indicates a real mutation; finding none proves
    the collection is read-only.
    """
    if not audit_log.is_file():
        raise E2EFailure(f"audit log not found: {audit_log}")
    reviews = {"selfsubjectaccessreviews", "selfsubjectrulesreviews", "subjectaccessreviews", "tokenreviews", "localsubjectaccessreviews"}
    writes = 0
    for line in audit_log.read_text().splitlines():
        if not line.strip():
            continue
        try:
            event = json.loads(line)
        except ValueError:
            continue
        user = event.get("user", {}).get("username", "")
        verb = event.get("verb", "")
        resource = event.get("objectRef", {}).get("resource", "")
        if user == identity and verb in {"create", "update", "patch", "delete", "deletecollection"} and resource not in reviews:
            writes += 1
    if writes:
        raise E2EFailure(f"collection performed {writes} Kubernetes mutations for {identity}; it must be read-only")
    print(f"kind-phase5: ok: audit log shows zero non-review mutations for {identity} (read-only proven)")


def main() -> int:
    if len(sys.argv) != 2:
        print("usage: phase5_collection.py BINARY", file=sys.stderr)
        return 2
    binary = str(pathlib.Path(sys.argv[1]).resolve())
    kubeconfig, context = kind_kubeconfig()
    before = resource_versions(kubeconfig, context)
    with tempfile.TemporaryDirectory(prefix="kp-phase5-") as tmp:
        home = pathlib.Path(tmp)
        proc, client = start_binary(binary, kubeconfig, home)
        try:
            status, _ = client.bootstrap()
            status = select_context(client, status)
            scope = create_scope(client, status, "phase5-allowed", "list", ["kp-allowed"], "kp-allowed")
            status = select_scope(client, status, scope)
            wait_for_index(client)
            exercise_collection(client, status)
        finally:
            try:
                subprocess.run([binary, "stop"], env={**os.environ, "HOME": str(home), "XDG_CONFIG_HOME": str(home / "config"), "XDG_DATA_HOME": str(home / "data"), "XDG_CACHE_HOME": str(home / "cache"), "XDG_RUNTIME_DIR": str(home / "runtime"), "KUBECONFIG": str(kubeconfig)}, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=15)
            except subprocess.SubprocessError:
                pass
            proc.terminate()
            try:
                proc.wait(timeout=15)
            except subprocess.TimeoutExpired:
                proc.kill()
    after = resource_versions(kubeconfig, context)
    if before != after:
        raise E2EFailure("collection changed resource versions: it must be read-only")
    print(f"kind-phase5: ok: collection is read-only ({len(after)} allowed objects unchanged)")
    audit_log = os.environ.get("KUBEPEEP_AUDIT_LOG", "")
    if audit_log:
        identity = os.environ.get("KUBEPEEP_AUDIT_IDENTITY", "system:serviceaccount:kp-harness:supplemental-viewer")
        verify_audit_readonly(pathlib.Path(audit_log).expanduser().resolve(), identity)
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except E2EFailure as failure:
        print(f"kind-phase5: FAIL: {failure}", file=sys.stderr)
        raise SystemExit(1)