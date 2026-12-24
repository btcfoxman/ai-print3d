import hashlib
import json
import unittest
from unittest.mock import patch
import publish_node as release


class PublishTest(unittest.TestCase):
    def test_readback_before_activation(self):
        raw = b"fixture"
        sha = hashlib.sha256(raw).hexdigest()
        meta = json.dumps(dict(size=len(raw),sha256=sha,version="1.0.1")).encode()
        with patch.object(release, "command", side_effect=[
            {"put":{}},{"get":{}},{"published":"1.0.1"}]) as command, \
             patch.object(release,"transfer",side_effect=[None,sha]):
            release.publish([],meta,raw)
            self.assertEqual([v.args[1] for v in command.call_args_list],["prepare","complete","publish"])
        with patch.object(release, "command",return_value={"get":{}}) as command, \
             patch.object(release,"transfer",return_value="bad"), patch.object(release.time,"sleep"):
            with self.assertRaises(ValueError):
                release.publish([],meta,raw)
            self.assertEqual([v.args[1] for v in command.call_args_list],["prepare"]*3)
