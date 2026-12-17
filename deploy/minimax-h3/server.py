"""Private MiniMax H3 v2 adapter for the New API Hailuo task plugin."""

import argparse
import hashlib
import hmac
import json
import logging
import os
import re
import secrets
import shutil
import sqlite3
import threading
import time
from contextlib import closing
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.error import URLError
from urllib.parse import parse_qs, urlsplit
from urllib.request import Request, urlopen


TASK_ID = r"h3_[0-9a-f]{32}"
MODEL = "MiniMax-H3"
DURATION = 10
RESOLUTION = "768P"
MAX_ACTIVE = 2
RETRY_AFTER = 60
MEDIA_LIFETIME = 24 * 3600
RETENTION = 2 * MEDIA_LIFETIME
MIN_FREE = 1 << 30


class APIError(Exception):
    def __init__(self, status, message):
        super().__init__(message)
        self.status = status


def read_prompt(payload):
    if not isinstance(payload, dict):
        raise APIError(400, "Expected a JSON object")
    if (
        str(payload.get("model", "")).lower() != MODEL.lower()
        or str(payload.get("resolution", "")).upper() != RESOLUTION
        or payload.get("duration") != DURATION
        or payload.get("ratio", "16:9") not in ("16:9", "adaptive")
    ):
        raise APIError(400, "Supported: MiniMax-H3, 768P, 10 seconds, landscape")
    content = payload.get("content")
    if not isinstance(content, list) or not content:
        raise APIError(400, "Text content is required")
    parts = []
    for item in content:
        if not isinstance(item, dict) or item.get("type") != "text" or not isinstance(item.get("text"), str):
            raise APIError(400, "Only text-to-video is supported")
        parts.append(item["text"].strip())
    prompt = "\n".join(parts).strip()
    if not prompt or len(prompt) > 5000:
        raise APIError(400, "Text must contain 1 to 5000 characters")
    return prompt


def media_range(value, size):
    match = re.fullmatch(r"bytes=([0-9]{0,18})-([0-9]{0,18})", value)
    if not match or not (match[1] or match[2]) or size <= 0:
        return None
    if not match[1]:
        count = int(match[2])
        return (max(0, size - count), size - 1) if count else None
    start = int(match[1])
    end = min(int(match[2]), size - 1) if match[2] else size - 1
    return (start, end) if start <= end else None


class Backend:
    def __init__(self, state, output, workflow, engine, origin, secret):
        self.database = state / "jobs.sqlite3"
        self.output = output.resolve()
        self.workflow = workflow.read_text(encoding="utf-8")
        nodes = json.loads(self.workflow)["prompt"]
        video = nodes["140:131"]["inputs"]
        if (
            (video["width"], video["height"], video["length"]) != (1344, 768, 243)
            or nodes["140:124"]["inputs"]["steps"] != 16
            or nodes["200"]["inputs"]["selection"] != "sol-attn"
        ):
            raise ValueError("Expected the validated 768P H3 workflow")
        self.engine = engine
        self.origin = origin
        self.secret = secret
        self.awake = threading.Event()
        with closing(self.connect()) as db, db:
            db.execute("PRAGMA journal_mode=WAL")
            db.execute(
                "CREATE TABLE IF NOT EXISTS jobs (id TEXT PRIMARY KEY, "
                "prompt TEXT NOT NULL, status TEXT NOT NULL, created INTEGER NOT NULL, "
                "updated INTEGER NOT NULL, upstream TEXT, output TEXT, error TEXT)"
            )
            db.execute(
                "UPDATE jobs SET status='failed', error='Interrupted before ComfyUI acceptance', "
                "updated=? WHERE status='running' AND upstream IS NULL",
                (int(time.time()),),
            )

    def connect(self):
        db = sqlite3.connect(self.database)
        db.row_factory = sqlite3.Row
        return db

    def enqueue(self, prompt):
        task_id = "h3_" + secrets.token_hex(16)
        now = int(time.time())
        with closing(self.connect()) as db, db:
            db.execute("BEGIN IMMEDIATE")
            active = db.execute("SELECT count(*) FROM jobs WHERE status IN ('queued','running')").fetchone()[0]
            if active >= MAX_ACTIVE:
                raise APIError(429, "The single-GPU video queue is full")
            if shutil.disk_usage(self.output).free < MIN_FREE:
                raise APIError(503, "Video storage is temporarily unavailable")
            db.execute(
                "INSERT INTO jobs (id,prompt,status,created,updated) VALUES (?,?,'queued',?,?)",
                (task_id, prompt, now, now),
            )
        self.awake.set()
        return task_id

    def get(self, task_id):
        with closing(self.connect()) as db:
            row = db.execute("SELECT * FROM jobs WHERE id=?", (task_id,)).fetchone()
        if row is None:
            raise APIError(404, "Task not found")
        return row

    def claim(self):
        with closing(self.connect()) as db, db:
            row = db.execute(
                "SELECT * FROM jobs WHERE status IN ('running','queued') "
                "ORDER BY status='running' DESC, created, rowid LIMIT 1"
            ).fetchone()
            if row is None:
                return None
            db.execute("UPDATE jobs SET status='running', updated=? WHERE id=?", (int(time.time()), row["id"]))
        return row

    def update(self, task_id, status, upstream=None, output=None, error=None):
        with closing(self.connect()) as db, db:
            db.execute(
                "UPDATE jobs SET status=?, updated=?, upstream=COALESCE(?,upstream), output=?, "
                "error=?, prompt=CASE WHEN ? IN ('failed','succeeded') THEN '' ELSE prompt END WHERE id=?",
                (status, int(time.time()), upstream, output, error, status, task_id),
            )

    def call_engine(self, path, payload=None):
        data = None if payload is None else json.dumps(payload).encode()
        request = Request(self.engine + path, data, {"Content-Type": "application/json"})
        with urlopen(request, timeout=8) as response:
            return json.load(response)

    def run_job(self, job):
        task_id = job["id"]
        upstream = job["upstream"]
        if upstream is None:
            graph = json.loads(self.workflow)
            nodes = graph["prompt"]
            nodes["140:131"]["inputs"]["prompt"] = job["prompt"]
            nodes["140:129"]["inputs"]["noise_seed"] = secrets.randbits(63)
            nodes["92"]["inputs"]["filename_prefix"] = task_id
            upstream = self.call_engine("/prompt", graph)["prompt_id"]
            if not re.fullmatch(r"[0-9a-f-]{36}", upstream):
                raise ValueError("ComfyUI returned an invalid task identifier")
            self.update(task_id, "running", upstream=upstream)
        deadline = time.monotonic() + 1200
        while time.monotonic() < deadline:
            try:
                result = self.call_engine("/history/" + upstream).get(upstream)
            except (URLError, TimeoutError):
                result = None
            if result:
                if result["status"]["status_str"] != "success":
                    raise ValueError("ComfyUI failed to generate the video")
                outputs = result["outputs"]["92"]
                names = [
                    entry["filename"]
                    for entries in outputs.values() if isinstance(entries, list)
                    for entry in entries
                    if isinstance(entry, dict) and entry.get("type") == "output" and not entry.get("subfolder")
                ]
                if len(names) != 1 or not self.media_file(task_id, names[0]).is_file():
                    raise ValueError("Video output is unavailable")
                self.update(task_id, "succeeded", output=names[0])
                return
            time.sleep(2)
        raise TimeoutError("ComfyUI did not report a terminal result")

    def media_file(self, task_id, name):
        if not name or not re.fullmatch(re.escape(task_id) + r"_[0-9]+_?\.mp4", name):
            raise APIError(404, "Video unavailable")
        path = self.output / name
        if path.is_symlink():
            raise APIError(404, "Video unavailable")
        return path

    def signature(self, task_id, expiry):
        return hmac.new(self.secret, f"{task_id}:{expiry}".encode(), hashlib.sha256).hexdigest()

    def prune(self):
        cutoff = int(time.time()) - RETENTION
        with closing(self.connect()) as db, db:
            rows = db.execute("SELECT id,output FROM jobs WHERE updated<? AND status IN ('succeeded','failed')", (cutoff,)).fetchall()
            for row in rows:
                if row["output"]:
                    self.media_file(row["id"], row["output"]).unlink(missing_ok=True)
                db.execute("DELETE FROM jobs WHERE id=?", (row["id"],))

    def work(self):
        while True:
            self.awake.clear()
            try:
                self.prune()
                job = self.claim()
            except (OSError, sqlite3.Error):
                logging.exception("Cannot access H3 task storage")
                self.awake.wait(5)
                continue
            if job is None:
                self.awake.wait(30)
                continue
            try:
                self.run_job(job)
                logging.info("Completed %s", job["id"])
            except (APIError, KeyError, OSError, ValueError):
                logging.exception("Failed %s", job["id"])
                self.update(job["id"], "failed", error="Video generation did not complete")

    def query(self, task_id):
        job = self.get(task_id)
        task = {"id": task_id, "status": job["status"], "resolution": RESOLUTION, "duration": DURATION}
        if job["status"] == "succeeded":
            expiry = job["updated"] + MEDIA_LIFETIME
            task["content"] = {"url": f"{self.origin}/artifacts/{task_id}?expires={expiry}&sig={self.signature(task_id, expiry)}"}
            task["usage"] = {"output_seconds": DURATION}
        elif job["error"]:
            task["error"] = {"message": job["error"]}
        return {"task": task}


class Handler(BaseHTTPRequestHandler):
    def log_request(self, code="-", size="-"):
        logging.info("%s %s HTTP %s", self.command, urlsplit(self.path).path, code)

    def json_response(self, status, value):
        body = json.dumps(value, ensure_ascii=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Cache-Control", "no-store")
        self.send_header("Content-Length", str(len(body)))
        if status in (429, 503):
            self.send_header("Retry-After", str(RETRY_AFTER))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def authenticated(self):
        auth = self.headers.get("Authorization", "").encode()
        if not hmac.compare_digest(auth, b"Bearer " + self.server.backend.secret):
            raise APIError(401, "Unauthorized")

    def do_POST(self):
        try:
            self.authenticated()
            if self.path != "/v2/video_generation":
                raise APIError(404, "Not found")
            length = int(self.headers.get("Content-Length", "0"))
            if not 1 <= length <= 65536:
                raise APIError(413, "Request size is out of range")
            prompt = read_prompt(json.loads(self.rfile.read(length)))
            self.json_response(200, {"task_id": self.server.backend.enqueue(prompt)})
        except (ValueError, UnicodeError):
            self.fail(APIError(400, "Invalid JSON request"))
        except APIError as error:
            self.fail(error)
        except (OSError, sqlite3.Error):
            logging.exception("Could not accept video request")
            self.fail(APIError(503, "Video service temporarily unavailable"))

    def fail(self, error):
        self.json_response(error.status, {"error": {"http_code": error.status, "message": str(error)}})

    def do_GET(self):
        try:
            backend = self.server.backend
            request = urlsplit(self.path)
            if request.path == "/healthz":
                backend.call_engine("/system_stats")
                self.json_response(200, {"status": "ok"})
                return
            self.authenticated()
            query = re.fullmatch(r"/v2/query/video_generation/(" + TASK_ID + ")", request.path)
            if query:
                self.json_response(200, backend.query(query[1]))
                return
            artifact = re.fullmatch(r"/artifacts/(" + TASK_ID + ")", request.path)
            if not artifact:
                raise APIError(404, "Not found")
            signed = parse_qs(request.query)
            try:
                expiry = int(signed["expires"][0])
                signature = signed["sig"][0]
            except (KeyError, ValueError, IndexError):
                raise APIError(403, "Invalid artifact signature") from None
            if (
                expiry < time.time()
                or not re.fullmatch(r"[0-9a-f]{64}", signature)
                or not hmac.compare_digest(signature, backend.signature(artifact[1], expiry))
            ):
                raise APIError(403, "Invalid or expired artifact signature")
            job = backend.get(artifact[1])
            path = backend.media_file(job["id"], job["output"])
            with path.open("rb") as video:
                self.send_video(video)
        except APIError as error:
            self.fail(error)
        except FileNotFoundError:
            self.fail(APIError(404, "Video unavailable"))
        except (BrokenPipeError, ConnectionResetError):
            return
        except (OSError, sqlite3.Error):
            self.fail(APIError(503, "Video service temporarily unavailable"))

    do_HEAD = do_GET

    def send_video(self, video):
        size = os.fstat(video.fileno()).st_size
        requested = self.headers.get("Range") if self.command == "GET" else None
        bounds = media_range(requested, size) if requested is not None else (0, size - 1)
        if bounds is None:
            self.send_response(416)
            self.send_header("Content-Range", f"bytes */{size}")
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        start, end = bounds
        remaining = end - start + 1
        self.send_response(206 if requested is not None else 200)
        self.send_header("Content-Type", "video/mp4")
        self.send_header("Content-Length", str(remaining))
        self.send_header("Accept-Ranges", "bytes")
        self.send_header("Cache-Control", "private, no-store")
        if requested is not None:
            self.send_header("Content-Range", f"bytes {start}-{end}/{size}")
        self.end_headers()
        if self.command == "HEAD":
            return
        video.seek(start)
        while remaining:
            block = video.read(min(remaining, 65536))
            if not block:
                return
            self.wfile.write(block)
            remaining -= len(block)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for field in ("state", "output", "workflow", "key-file"):
        parser.add_argument("--" + field, required=True, type=Path)
    parser.add_argument("--port", type=int, default=18245)
    parser.add_argument("--comfy-port", type=int, default=18188)
    args = parser.parse_args()
    os.umask(0o077)
    logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(message)s")
    args.state.mkdir(parents=True, exist_ok=True)
    args.output.mkdir(parents=True, exist_ok=True)
    secret = args.key_file.read_bytes().strip()
    if len(secret) < 32:
        raise ValueError("A channel credential of at least 32 bytes is required")
    origin = f"http://127.0.0.1:{args.port}"
    with ThreadingHTTPServer(("127.0.0.1", args.port), Handler) as server:
        server.backend = Backend(args.state, args.output, args.workflow, f"http://127.0.0.1:{args.comfy_port}", origin, secret)
        threading.Thread(target=server.backend.work, name="h3-worker", daemon=True).start()
        server.serve_forever()


if __name__ == "__main__":
    main()
