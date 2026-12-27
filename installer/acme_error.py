#!/usr/bin/env python3
"""acme_error.py < LOG: the last reason in Traefik's log why it has no
certificate from the ACME server, on one line; nothing while it has not given
up. What the file ACME_DNS_ENV holds, the DNS provider's credentials, is taken
out, and so is what follows a `?` in an address, where some providers take
them. install.sh asks it (test/acme_error_test.sh)."""
import os
import re
import sys
import urllib.parse

GAVE_UP = ("Unable to obtain ACME certificate", "is skipped from the resolvers list", "Unable to initialize ACME")

secrets = []
if os.environ.get("ACME_DNS_ENV"):
    for line in open(os.environ["ACME_DNS_ENV"]):
        value = line.partition("=")[2].strip()
        if value and not line.startswith("#"):
            secrets += [value, urllib.parse.quote(value, safe=""), urllib.parse.quote_plus(value)]

# A unit's certificate, which Traefik asks for too, is not waited for.
platform = "*.garrison." + os.environ.get("DOMAIN", "")
why = ""
for line in sys.stdin:
    if any(g in line for g in GAVE_UP) and ("domains=" not in line or platform in line):
        why = line
why = re.sub(r"\x1b\[[0-9;]*m", "", why).strip()
# Its time and level say nothing here; the error itself is enough.
error = re.search(r'\berror=("(?:[^"\\]|\\.)*"|.*)', why)
if error:
    why = error[1].strip('"').replace('\\"', '"').replace("\\n", " ")
why = re.sub(r'\?[^\s"]*', "?...", why)
for s in sorted(set(secrets), key=len, reverse=True):
    why = why.replace(s, "***")
print(why[:600])
