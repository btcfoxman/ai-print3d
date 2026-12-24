from hashlib import sha256
from io import BytesIO
from pathlib import Path
import tempfile
from threading import Event
import unittest
from unittest.mock import patch

from cryptography.hazmat.primitives.asymmetric.ed25519 import Ed25519PrivateKey
from cryptography.exceptions import InvalidSignature

import node_update as update


class UpdateTests(unittest.TestCase):
    def setUp(self):
        self.home = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.object(update, "home", return_value=self.home))
        self.launch = self.enterContext(patch.object(update, "launch"))
        self.opener = self.enterContext(patch("workshop.build_opener")).return_value
        self.grant = self.enterContext(patch("workshop.get_source",return_value=(
            "https://objects.example/test", {"X-Fixture":"signed"},6,9999999999)))
        key = Ed25519PrivateKey.generate()
        self.enterContext(patch.object(update,"PUBLIC_KEY",key.public_key().public_bytes_raw()))
        data = b"MZfile"
        sha = sha256(data).hexdigest()
        self.meta = dict(version="1.0.99999999", revision="a"*40, sha256=sha, size=len(data))
        msg = f"print3d-win-x64\n1.0.99999999\n{'a'*40}\n6\n{sha}\n".encode()
        self.meta["signature"] = key.sign(msg).hex()
        self.cfg = dict(site="https://example.org", token="node")
        self.stop = Event()

    def reply(self, raw):
        reply = BytesIO(raw)
        reply.status = 206
        reply.headers = {"Content-Range":"bytes 0-5/6"}
        self.opener.open.return_value = reply

    def activate(self):
        return update.activate(self.meta,self.cfg,self.stop,lambda _: None,["--resume"])

    def test_verified_handoff_and_shortcut(self):
        self.reply(b"MZfile")
        self.assertTrue(self.activate())
        self.assertIn("?external=1",self.grant.call_args.args[0])
        req=self.opener.open.call_args.args[0]
        self.assertNotIn("Authorization",req.headers)
        self.assertEqual(req.headers["X-fixture"],"signed")
        self.assertEqual(self.launch.call_count,2)
        self.assertEqual(self.launch.call_args_list[0].args[1],["--self-test"])
        self.assertEqual(self.launch.call_args_list[1].args[1],["--resume"])
        self.assertTrue(update.redirect())
        update.verify(self.meta).write_bytes(b"broken")
        self.assertFalse(update.redirect())

    def test_manual_upgrade_does_not_relaunch_older_cache(self):
        self.reply(b"MZfile")
        self.activate()
        with patch.object(update,"VERSION","1.0.100000000"):
            self.assertFalse(update.redirect())

    def test_failed_self_test_does_not_activate(self):
        self.reply(b"MZfile")
        self.launch.side_effect = OSError()
        with self.assertRaises(OSError):
            self.activate()
        self.assertFalse(update.redirect())

    def test_reject_wrong_signature_or_wrong_binary(self):
        self.reply(b"bogus!")
        with self.assertRaises(ValueError):
            self.activate()
        self.meta["version"]="1.0.99999998"
        with self.assertRaises(InvalidSignature):
            self.activate()
        self.launch.assert_not_called()

    def test_stable_profile_and_stop(self):
        self.assertEqual(update.identity(),update.identity())
        self.stop.set()
        self.assertFalse(self.activate())
        self.opener.open.assert_not_called()
        self.launch.assert_not_called()
