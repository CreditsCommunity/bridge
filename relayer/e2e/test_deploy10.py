"""deploy10.py's connection to the node: a node ends one that is idle for 30 s, and a build can take longer."""
import sys
import types
import unittest
from unittest import mock

import deploy10


def answer(**fields):
    return types.SimpleNamespace(status=types.SimpleNamespace(code=0, message=""), **fields)


class Client:
    """An API client whose node has ended the connection once `idle` is set."""

    def __init__(self):
        self.idle = self.closed = False

    def __getattr__(self, name):
        if name.startswith("_"):
            raise AttributeError(name)

        def call(*_):
            if self.idle or self.closed:
                raise EOFError(f"{name} on an ended connection")
            return answer(lastTransactionInnerId=0)
        return call

    def close(self):
        self.closed = True


class DeployerConnection(unittest.TestCase):
    def test_a_long_build_does_not_cost_the_connection(self):
        clients = []

        def make_client(*_, **__):
            clients.append(Client())
            return clients[-1]

        def build(*_):  # so long that the node ends every connection it has
            for c in clients:
                c.idle = True
            return [], "", 0

        key = mock.MagicMock()
        key.verify_key = b"\1" * 32
        tx = types.SimpleNamespace(target=b"\2" * 32, signature=None)
        # the packages are not needed: no byte is sent
        packages = {name: mock.MagicMock() for name in ("thriftpy2", "thriftpy2.protocol", "thriftpy2.transport",
                                                        "base58")}
        packages["thriftpy2.rpc"] = types.SimpleNamespace(make_client=make_client)
        with mock.patch.dict(sys.modules, packages), \
                mock.patch.object(deploy10.deploy_tx, "thrift", lambda: (mock.MagicMock(), mock.MagicMock())), \
                mock.patch.object(deploy10.deploy_tx, "deploy_transaction", lambda *_, **__: tx), \
                mock.patch.object(deploy10.deploy_tx, "signed_payload", lambda _: b""), \
                mock.patch.object(deploy10.subprocess, "run",
                                  lambda *_, **__: types.SimpleNamespace(returncode=0, stdout="", stderr="")), \
                mock.patch.object(deploy10.Deployer, "build", build):
            d = deploy10.Deployer("127.0.0.1", 9090, key, "c0", "/nowhere")
            for name in ("CsUsdcRegistry", "CsUsdcBonds"):
                d.deploy(name, {})
        self.assertEqual([c.closed for c in clients[:-1]], [True] * (len(clients) - 1), "old connections are closed")


if __name__ == "__main__":
    unittest.main()
