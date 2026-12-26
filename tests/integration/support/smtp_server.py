"""Loopback SMTP server for the email adaptor tests.

The behaviour under test is an SMTP conversation, so the server is a real one
rather than a stub: the adaptor classifies a delivery from the reply code the
server actually sends, and a mock cannot reproduce that. Python 3.13 removed the
``smtpd`` module, so the server is written directly on ``socket``.

The port is ephemeral and reported through ``port``. A fixed port would collide
with a developer's own relay and with a parallel run, and the collision would
surface as an unrelated failure.

The reply to ``RCPT TO`` and to the end of ``DATA`` is a field rather than a
constant, so a test can make the server refuse a recipient or a message and
observe how the delivery is classified.
"""

from __future__ import annotations

import base64
import socket
import threading
import time
from dataclasses import dataclass, field


@dataclass
class Message:
    """One message the server accepted."""

    mail_from: str
    recipients: list[str]
    data: str
    authenticated: str


@dataclass
class SmtpServer:
    """Own one loopback SMTP server and the messages it received."""

    rcpt_reply: str = "250 2.1.5 OK"
    data_reply: str = "250 2.0.0 message accepted"
    messages: list[Message] = field(default_factory=list)
    _listener: socket.socket | None = None
    _thread: threading.Thread | None = None
    _stop: threading.Event = field(default_factory=threading.Event)
    _lock: threading.Lock = field(default_factory=threading.Lock)

    def start(self) -> "SmtpServer":
        """Bind an ephemeral port and serve in a background thread."""
        if self._listener is not None:
            raise RuntimeError("smtp server already started by this handle")
        listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        listener.bind(("127.0.0.1", 0))
        listener.listen(8)
        listener.settimeout(0.2)
        self._listener = listener
        self._thread = threading.Thread(target=self._serve, daemon=True)
        self._thread.start()
        return self

    @property
    def port(self) -> int:
        """Return the port the server is listening on."""
        if self._listener is None:
            raise RuntimeError("smtp server is not started")
        return int(self._listener.getsockname()[1])

    def stop(self) -> None:
        """Stop accepting and wait for the accept loop to finish."""
        self._stop.set()
        listener = self._listener
        self._listener = None
        if listener is not None:
            listener.close()
        thread = self._thread
        self._thread = None
        if thread is not None:
            thread.join(timeout=5.0)

    def wait_for(self, count: int, timeout: float = 10.0) -> bool:
        """Wait until at least ``count`` messages have been accepted."""
        deadline = time.monotonic() + timeout
        while time.monotonic() < deadline:
            with self._lock:
                if len(self.messages) >= count:
                    return True
            time.sleep(0.05)
        return False

    def _serve(self) -> None:
        """Accept connections until the server is stopped."""
        while not self._stop.is_set():
            listener = self._listener
            if listener is None:
                return
            try:
                conn, _ = listener.accept()
            except socket.timeout:
                continue
            except OSError:
                return
            threading.Thread(target=self._handle, args=(conn,), daemon=True).start()

    def _handle(self, conn: socket.socket) -> None:
        """Run one SMTP session on a connection."""
        reader = None
        try:
            conn.settimeout(10.0)
            reader = conn.makefile("rb")
            self._send(conn, "220 localhost ESMTP")
            mail_from = ""
            recipients: list[str] = []
            authenticated = ""
            while True:
                raw = reader.readline()
                if not raw:
                    return
                line = raw.decode("utf-8", errors="replace").rstrip("\r\n")
                upper = line.upper()
                if upper.startswith("EHLO"):
                    self._send(conn, "250-localhost\r\n250-AUTH PLAIN\r\n250 OK")
                elif upper.startswith("HELO"):
                    self._send(conn, "250 localhost")
                elif upper.startswith("AUTH PLAIN"):
                    authenticated = _plain_username(line)
                    self._send(conn, "235 2.7.0 Authentication successful")
                elif upper.startswith("MAIL FROM:"):
                    mail_from = _address(line)
                    self._send(conn, "250 2.1.0 OK")
                elif upper.startswith("RCPT TO:"):
                    recipients.append(_address(line))
                    self._send(conn, self.rcpt_reply)
                elif upper == "DATA":
                    self._send(conn, "354 End data with <CR><LF>.<CR><LF>")
                    data = _read_data(reader)
                    with self._lock:
                        self.messages.append(
                            Message(mail_from, list(recipients), data, authenticated)
                        )
                    self._send(conn, self.data_reply)
                    mail_from = ""
                    recipients = []
                elif upper == "RSET":
                    mail_from = ""
                    recipients = []
                    self._send(conn, "250 2.0.0 OK")
                elif upper == "QUIT":
                    self._send(conn, "221 2.0.0 Bye")
                    return
                else:
                    self._send(conn, "500 5.5.1 unrecognised command")
        except OSError:
            return
        finally:
            if reader is not None:
                try:
                    reader.close()
                except OSError:
                    pass
            try:
                conn.close()
            except OSError:
                pass

    @staticmethod
    def _send(conn: socket.socket, text: str) -> None:
        """Write one reply, terminated with CRLF."""
        conn.sendall((text + "\r\n").encode("utf-8"))


def _address(line: str) -> str:
    """Return the address inside the angle brackets of a command line."""
    start = line.find("<")
    end = line.find(">", start + 1)
    if start == -1 or end == -1:
        return ""
    return line[start + 1 : end]


def _plain_username(line: str) -> str:
    """Return the username from an ``AUTH PLAIN`` command line."""
    parts = line.split(None, 2)
    if len(parts) < 3:
        return ""
    try:
        decoded = base64.b64decode(parts[2]).decode("utf-8", errors="replace")
    except Exception:
        return ""
    fields = decoded.split("\0")
    return fields[1] if len(fields) > 1 else ""


def _read_data(reader) -> str:
    """Read the message body up to the terminating dot line."""
    lines: list[str] = []
    while True:
        raw = reader.readline()
        if not raw:
            break
        text = raw.decode("utf-8", errors="replace")
        if text in (".\r\n", ".\n"):
            break
        if text.startswith(".."):
            text = text[1:]
        lines.append(text)
    return "".join(lines)
