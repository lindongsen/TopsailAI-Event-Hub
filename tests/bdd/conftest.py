"""Reuse the integration suite's service and database fixtures.

The BDD scenarios observe the same real service and real PostgreSQL, so they must
not build a second boundary. The integration conftest is loaded by file path under a
distinct module name, because pytest already registers this directory's conftest
under the name "conftest" and a second module with that name is rejected. Loading it
by path keeps one definition of "a running service" and one definition of "the
database is reachable", which is what stops the two suites from disagreeing about
the environment they test.
"""

from __future__ import annotations

import importlib.util
import pathlib

_INTEGRATION_CONFTEST = pathlib.Path(__file__).resolve().parent.parent / "integration" / "conftest.py"

_spec = importlib.util.spec_from_file_location("event_hub_integration_conftest", _INTEGRATION_CONFTEST)
_module = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_module)

base_url = _module.base_url
running_service = _module.running_service
database_ready = _module.database_ready
identity = _module.identity
client = _module.client
run_source = _module.run_source
