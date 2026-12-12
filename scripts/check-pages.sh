#!/usr/bin/env bash
set -euo pipefail

# Check that scripts/build-pages.sh assembles the published site correctly:
# exactly three files, a byte-identical client metadata document whose
# client_id is its own published address, and the CNAME for syndic.chat. It
# also checks that the build refuses to run over an existing document.
# JSON is parsed with python3, which is present on the GitHub Ubuntu runner
# and on macOS.

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
expected_client_id="https://syndic.chat/oauth/client-metadata.json"

work_directory="$(mktemp -d)"
trap "rm -rf '${work_directory}'" EXIT

site_directory="${work_directory}/site"
bash "${repository_root}/scripts/build-pages.sh" "${site_directory}"

actual_files="$(cd "${site_directory}" && find . -mindepth 1 | LC_ALL=C sort)"
expected_files="$(printf '%s\n' ./.nojekyll ./CNAME ./oauth ./oauth/client-metadata.json | LC_ALL=C sort)"
if [[ "${actual_files}" != "${expected_files}" ]]; then
	echo "ERROR: unexpected site contents:" >&2
	echo "${actual_files}" >&2
	exit 1
fi
if [[ ! -f "${site_directory}/oauth/client-metadata.json" || ! -f "${site_directory}/CNAME" || ! -f "${site_directory}/.nojekyll" || -L "${site_directory}/oauth" ]]; then
	echo "ERROR: site entries are not regular files" >&2
	exit 1
fi

if [[ -s "${site_directory}/.nojekyll" ]]; then
	echo "ERROR: .nojekyll is not empty" >&2
	exit 1
fi

if ! cmp -s "${repository_root}/docs/oauth/client-metadata.json" "${site_directory}/oauth/client-metadata.json"; then
	echo "ERROR: published document differs from docs/oauth/client-metadata.json" >&2
	exit 1
fi

if ! python3 - "${site_directory}/oauth/client-metadata.json" "${expected_client_id}" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as document:
    client_id = json.load(document).get("client_id")
sys.exit(0 if client_id == sys.argv[2] else 1)
PY
then
	echo "ERROR: client_id of the document is not ${expected_client_id}" >&2
	exit 1
fi

if ! cmp -s "${site_directory}/CNAME" <(printf 'syndic.chat\n'); then
	echo "ERROR: CNAME is not exactly 'syndic.chat' and one line feed" >&2
	exit 1
fi

# A build into a directory that already holds the document must fail.
occupied_directory="${work_directory}/occupied"
mkdir -p "${occupied_directory}/oauth"
printf '{}\n' >"${occupied_directory}/oauth/client-metadata.json"
if bash "${repository_root}/scripts/build-pages.sh" "${occupied_directory}" 2>/dev/null; then
	echo "ERROR: build-pages.sh succeeded over an existing oauth/client-metadata.json" >&2
	exit 1
fi

echo "OK: published site is correct"
