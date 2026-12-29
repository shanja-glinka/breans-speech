"""Asks for the headers of every pinned file and reports a changed or missing one. Downloads nothing.

Usage: python3 catalogue/check.py
"""

import json
import pathlib
import sys
import urllib.error
import urllib.request


class Stop(urllib.request.HTTPRedirectHandler):
    """The hub describes the file in the first answer, before it redirects to its storage."""

    def redirect_request(self, *_):
        return None


def head(url, opener):
    request = urllib.request.Request(url, method="HEAD", headers={"User-Agent": "breans-speech-catalogue-check"})
    try:
        with opener.open(request, timeout=30) as response:
            return response.status, response.headers
    except urllib.error.HTTPError as error:
        return error.code, error.headers


def problem(file):
    status, headers = head(file["url"], urllib.request.build_opener(Stop))
    if status in (301, 302, 307, 308) and "X-Linked-Etag" not in headers:
        status, headers = head(file["url"], urllib.request.build_opener())
    if status >= 400:
        return f"answers {status}"
    size = headers.get("X-Linked-Size") or headers.get("Content-Length")
    if size and int(size) != file["bytes"]:
        return f"has {size} bytes instead of {file['bytes']}"
    digest = (headers.get("X-Linked-Etag") or "").strip('"')
    if len(digest) == 64 and digest != file["sha256"]:
        return f"has the digest {digest}"
    return None


def files(node):
    if isinstance(node, dict):
        if "url" in node and "sha256" in node:
            yield node
        for value in node.values():
            yield from files(value)
    elif isinstance(node, list):
        for value in node:
            yield from files(value)


def main():
    pins = {}
    for path in sorted(pathlib.Path(__file__).parent.glob("*.json")):
        for file in files(json.loads(path.read_text())):
            pins[file["url"]] = file
    failed = 0
    for url, file in pins.items():
        if reason := problem(file):
            failed += 1
            print(f"{url} {reason}")
    print(f"{len(pins)} files checked, {failed} changed")
    sys.exit(bool(failed))


main()
