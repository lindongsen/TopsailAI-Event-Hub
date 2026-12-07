"""Acceptance C3 and the E group: the shape of the delivered service.

These checks are file level rather than request level, because what they assert is
the absence of a surface and the presence of a deliverable. A missing admin route
cannot be proven by calling one endpoint; it has to be proven against the route
table and the configuration the service reads.

The repository root is resolved from this file rather than from the working
directory, so the suite behaves the same whether it is run from the project folder
or from ``tests/integration``.
"""

from __future__ import annotations

import re
from pathlib import Path

import pytest

pytestmark = pytest.mark.integration

PROJECT = Path(__file__).resolve().parents[2]


def read(relative: str) -> str:
    """Return the text of a file inside the project."""
    return (PROJECT / relative).read_text(encoding="utf-8")


def test_no_admin_route_is_registered() -> None:
    """C3: the route table exposes no administrative surface.

    The contract states there is no admin role. A route named admin would create
    one regardless of what the documentation says, so the route table is the
    authority this assertion reads.
    """
    router = read("src/routes/router.go")

    assert "admin" not in router.lower(), "the router registers an admin route"


def test_the_service_reads_no_admin_credential() -> None:
    """C3: no source file references an admin API key or a bearer check."""
    offenders = []
    for path in list((PROJECT / "src").rglob("*.go")) + list((PROJECT / "cmd").rglob("*.go")):
        text = path.read_text(encoding="utf-8")
        has_admin_key = "ADMIN_API_KEY" in text
        has_bearer_check = "Authorization" in text and "Bearer" in text
        if has_admin_key or has_bearer_check:
            offenders.append(str(path.relative_to(PROJECT)))

    assert not offenders, f"admin credential support found in {offenders}"


def test_the_documented_absence_of_admin_matches_the_code() -> None:
    """C3: the documentation states the absence, so a reader is not left guessing."""
    api = read("docs/API.md")

    assert "no admin role" in api.lower()
    assert "DATA_HUB_ADMIN_API_KEY" in api, "the absence must name the variable it refuses"


def test_api_documentation_uses_method_and_path_examples() -> None:
    """E1: examples are written as a method and a path, never as a shell command.

    A shell example embeds a host, a port, and a header spelling that drift away
    from the endpoint they describe. The method and path do not.
    """
    api = read("docs/API.md")

    assert "curl" not in api.lower(), "the API document contains a shell example"
    assert re.search(r"`(GET|POST|PUT|DELETE) /", api), "no method and path example found"


def test_exactly_one_skill_is_delivered() -> None:
    """E2: the project ships one skill, for the user role.

    A second skill would imply a second role, and the contract defines only one.
    """
    skills = sorted(path.name for path in (PROJECT / "skills").iterdir() if path.is_dir())

    assert skills == ["event-hub-user"], f"unexpected skill set: {skills}"


def test_the_skill_declares_a_name_and_a_description() -> None:
    """E2: the skill is discoverable, so an agent can select it without reading it."""
    skill = read("skills/event-hub-user/SKILL.md")
    front = skill.split("---")[1]

    assert re.search(r"^name:\s*event-hub-user\s*$", front, re.MULTILINE)
    assert re.search(r"^description:", front, re.MULTILINE)


def test_the_makefile_exposes_the_routine_targets() -> None:
    """E4: build, test, run, and lint are the entry points a developer expects."""
    makefile = read("Makefile")
    targets = set(re.findall(r"^([a-z][a-z-]*):", makefile, re.MULTILINE))

    for target in ("build", "test", "run", "lint"):
        assert target in targets, f"the Makefile has no {target} target"


def test_the_port_is_documented_in_the_project() -> None:
    """E5: a port nobody wrote down collides with the next service on the host.

    The check reads this project's own environment-variable document rather than a
    table in a parent repository. The project is a standalone repository, so a
    parent table does not exist and a test that reached for one would fail for a
    reason unrelated to the port.
    """
    variables = read("docs/Environment_Variables.md")

    assert re.search(r"`EVENT_HUB_PORT`.*`8005`", variables), (
        "port 8005 is not documented"
    )


def test_migrations_are_embedded_rather_than_read_from_disk() -> None:
    """E8: the binary carries its migrations, so it runs without the source tree.

    A migration loader that opens a path works in development and fails in a
    container, which is the deployment the service is built for.
    """
    migrate = read("src/db/migrate.go")

    assert "//go:embed migrations/*.sql" in migrate, "migrations are not embedded"
    assert "os.Open" not in migrate, "a migration is opened from disk"
    assert "filepath.Join" not in migrate, "a migration path is built at runtime"


def test_the_documented_default_page_size_is_the_one_the_service_applies(client) -> None:
    """D4: the running service applies its documented default rather than an ad hoc one.

    The default is configuration, so this asserts the value the service actually
    uses. A document that disagrees with the running default misleads every caller
    who omits the parameter.
    """
    response = client.get("/v1/events", query={"limit": None})

    assert response.status == 200, response.body
    assert response.data["limit"] == 20, f"the default page size is {response.data['limit']}"
