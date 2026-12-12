#!/usr/bin/env bash
set -euo pipefail

# Assemble the published GitHub Pages site into the given output directory.
# The site holds exactly three files and nothing else:
#   oauth/client-metadata.json  a byte-for-byte copy of docs/oauth/client-metadata.json
#   CNAME                       the custom domain, syndic.chat
#   .nojekyll                   empty; tells Pages not to run Jekyll
# The output directory must not exist or must be empty; otherwise the script
# fails and writes nothing. The script never deletes or overwrites a file.

if [[ $# -ne 1 ]]; then
	echo "usage: build-pages.sh <output directory>" >&2
	exit 2
fi
output_directory="$1"

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
document_source="${repository_root}/docs/oauth/client-metadata.json"

if [[ -e "${output_directory}" ]]; then
	if [[ ! -d "${output_directory}" ]]; then
		echo "ERROR: ${output_directory} exists and is not a directory" >&2
		exit 1
	fi
	if [[ -n "$(find "${output_directory}" -mindepth 1 -print -quit)" ]]; then
		echo "ERROR: ${output_directory} is not empty" >&2
		exit 1
	fi
fi

if [[ ! -f "${document_source}" ]]; then
	echo "ERROR: ${document_source} does not exist" >&2
	exit 1
fi

mkdir -p "${output_directory}"

# SITE CONTENT GOES HERE: any other site content is placed into the output
# directory at this point, before the document is copied. Today nothing is.

# The document's address is named by released binaries and by authorization
# servers that have seen it. It must never move, be replaced by site content,
# or redirect, so nothing under oauth/ may exist before the copy.
if [[ -e "${output_directory}/oauth" ]]; then
	echo "ERROR: ${output_directory}/oauth already exists; the client metadata document's address must not be taken by other content" >&2
	exit 1
fi

mkdir "${output_directory}/oauth"
cp "${document_source}" "${output_directory}/oauth/client-metadata.json"
printf 'syndic.chat\n' >"${output_directory}/CNAME"
: >"${output_directory}/.nojekyll"
