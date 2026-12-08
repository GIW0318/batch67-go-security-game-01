#!/usr/bin/env python3
"""Independent RFC 3492/IDNA oracle used to cross-check the Go implementation."""

import sys

VECTORS = {
    "аррӏе": "xn--80ak6aa92e",
    "bücher": "xn--bcher-kva",
    "αππλε": "xn--mxairta",
    "аррӏε": "xn--qxa9vtba92e",
    "аpple": "xn--pple-43d",
    "pаypаl": "xn--pypl-53dc",
    "exаmple": "xn--exmple-4nf",
    "αβγ": "xn--mxacd",
}

MALFORMED = [
    "xn--",
    "xn--zz",
    "xn--0",
    "xn--abc!",
    "xn--80ak6aa92",
    "xn--bcher-kv",
    "xn--pple-43",
]


def main() -> int:
    for unicode_label, expected_ace in VECTORS.items():
        actual = unicode_label.encode("idna").decode("ascii")
        if actual != expected_ace:
            print(f"encode mismatch: {unicode_label!r} -> {actual}, want {expected_ace}")
            return 1
        decoded = expected_ace.encode("ascii").decode("idna")
        if decoded != unicode_label:
            print(f"decode mismatch: {expected_ace} -> {decoded!r}, want {unicode_label!r}")
            return 1
        print(f"OK {expected_ace} <-> {unicode_label!r}")

    for label in MALFORMED:
        try:
            label.encode("ascii").decode("idna")
        except UnicodeError:
            print(f"OK rejected malformed {label}")
            continue
        print(f"malformed label accepted by Python IDNA: {label}")
        return 1
    print("Python Punycode oracle cross-check passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
