import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from server import APIError, Backend, VideoConfig, configure_workflow, media_range


class H3RecoveryTest(unittest.TestCase):
    def test_configured_duration_and_profile_defaults(self):
        settings = VideoConfig.load(Path(__file__).with_name("video-config.example.json"))
        self.assertEqual(settings.resolve(None, None)[:2], ("768P", 10))
        self.assertEqual(settings.resolve("480p", 4)[:2], ("480P", 4))
        self.assertEqual(settings.resolve("768p", 15)[:2], ("768P", 15))
        with self.assertRaises(APIError):
            settings.resolve("768p", 94)
        with self.assertRaises(APIError):
            settings.resolve("2K", 10)

    def test_workflow_pads_generation_and_cuts_audio_and_video_to_duration(self):
        for width, height, duration, padded in ((832, 480, 4, 124), (1344, 768, 15, 362)):
            with self.subTest(duration=duration):
                graph = {"prompt": {"140:131": {"inputs": {}}, "140:130": {"inputs": {"images": ["1", 0], "audio": ["2", 0]}}}}
                configure_workflow(graph, width, height, duration)
                nodes = graph["prompt"]
                self.assertEqual(nodes["140:131"]["inputs"], {"width": width, "height": height, "length": padded})
                self.assertEqual(nodes["201"]["inputs"]["length"], duration * 24)
                self.assertEqual(nodes["202"]["inputs"]["duration"], duration)

    def test_single_range_for_resumable_download(self):
        self.assertEqual(media_range("bytes=3-5", 10), (3, 5))
        self.assertEqual(media_range("bytes=7-", 10), (7, 9))
        self.assertEqual(media_range("bytes=-4", 10), (6, 9))
        self.assertIsNone(media_range("bytes=12-", 10))
        self.assertIsNone(media_range("bytes=0-1,4-5", 10))

    def test_resumed_job_uses_file_record_from_mixed_comfy_output(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            workflow = root / "workflow.json"
            workflow.write_text(
                json.dumps(
                    {
                        "prompt": {
                            "140:131": {"inputs": {"width": 1344, "height": 768, "length": 243}},
                            "140:130": {"inputs": {"fps": 24}},
                            "140:124": {"inputs": {"steps": 16}},
                            "200": {"inputs": {"selection": "sol-attn"}},
                        },
                    }
                )
            )
            origin = "http://127.0.0.1:18245"
            settings = VideoConfig.load(Path(__file__).with_name("video-config.example.json"))
            backend = Backend(root, root, workflow, "http://127.0.0.1:18188", origin, b"test-channel-key", settings)
            task = backend.enqueue({"model": "MiniMax-H3", "content": [{"type": "text", "text": "Pelican on a pier"}]})
            upstream = "8f2414c1-301a-405d-8463-2930ec7d4b41"
            backend.update(task, "running", upstream=upstream)
            filename = f"{task}_00001_.mp4"
            (root / filename).write_bytes(b"completed artifact")
            response = {
                upstream: {
                    "status": {"status_str": "success"},
                    "outputs": {
                        "92": {
                            "animated": [True],
                            "images": [{"type": "output", "filename": filename, "subfolder": ""}],
                        }
                    },
                }
            }
            with patch.object(backend, "call_engine", return_value=response) as call:
                backend.run_job(backend.claim())
                call.assert_called_once_with(f"/history/{upstream}")
            self.assertEqual(backend.get(task)["output"], filename)
            self.assertEqual(backend.query(task)["task"]["status"], "succeeded")


if __name__ == "__main__":
    unittest.main()
