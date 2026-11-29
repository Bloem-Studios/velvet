# Shared by scripts/deps/scan-images.sh, scripts/deps/trivy-scan.sh and
# scripts/deps/require-listed-images.sh (sourced, not run, from the repository root): reads
# scripts/deps/third-party-images.txt, the third-party images the release gate scans, and refuses a
# list it cannot trust before anything is scanned, pulled or bundled. Neither `make scan-images`
# nor the release workflow runs the deps tests, so the scripts hold the list themselves.
#
# third_party_read sets third_party_images to the listed references, one a line. It exits 2, before
# Trivy runs, when the list is missing or lists nothing, when a line (comments and blank lines
# aside) is anything but exactly name:tag@sha256:<64 hex> (a moving tag must never be scanned in
# place of the pinned digest, and a tagless digest cannot be bundled, which loads images by tag),
# when a reference is listed twice, and when a listed image has no exceptions file of its own.
#
# third_party_require <label> <reference>, after third_party_read, exits 2 unless the reference is
# exactly one of the listed ones: what the release and bundle scripts pull or save must be what the
# gate scanned, whatever an environment variable or an old .env says.
#
# Messages start with $third_party_who (default scan-images) and end with $third_party_stopped
# (default "nothing was scanned").

third_party_list=scripts/deps/third-party-images.txt
third_party_reference='[a-z0-9]([a-z0-9._/-]*[a-z0-9])?:[A-Za-z0-9_][A-Za-z0-9._-]*@sha256:[a-f0-9]{64}'
third_party_who=${third_party_who:-scan-images}
third_party_stopped=${third_party_stopped:-nothing was scanned}

# third_party_exceptions <reference> prints one listed image's own exceptions file,
# scripts/deps/trivyignore/<repository>.yaml: an exception for one image never applies to another.
third_party_exceptions() {
	tp_name=${1%%@*}
	printf 'scripts/deps/trivyignore/%s.yaml\n' "${tp_name%:*}"
}

third_party_read() {
	if [ ! -f "$third_party_list" ]; then
		echo "$third_party_who: $third_party_list is missing; $third_party_stopped" >&2
		exit 2
	fi
	third_party_images=
	tp_number=0
	while IFS= read -r tp_line || [ -n "$tp_line" ]; do
		tp_number=$((tp_number + 1))
		tp_reference=${tp_line%%#*}
		tp_reference=${tp_reference#"${tp_reference%%[![:space:]]*}"}
		tp_reference=${tp_reference%"${tp_reference##*[![:space:]]}"}
		[ -n "$tp_reference" ] || continue
		if ! printf '%s\n' "$tp_reference" | grep -Eqx "$third_party_reference"; then
			echo "$third_party_who: $third_party_list:$tp_number: '$tp_reference' is not name:tag@sha256:<64 hex>; $third_party_stopped" >&2
			exit 2
		fi
		case "
$third_party_images" in
		*"
$tp_reference
"*)
			echo "$third_party_who: $third_party_list:$tp_number: $tp_reference is listed twice; $third_party_stopped" >&2
			exit 2
			;;
		esac
		tp_exceptions=$(third_party_exceptions "$tp_reference")
		if [ ! -f "$tp_exceptions" ]; then
			echo "$third_party_who: $tp_reference has no exceptions file $tp_exceptions (write \`vulnerabilities: []\` for none); $third_party_stopped" >&2
			exit 2
		fi
		third_party_images="$third_party_images$tp_reference
"
	done <"$third_party_list"
	if [ -z "$third_party_images" ]; then
		echo "$third_party_who: $third_party_list lists no image; $third_party_stopped" >&2
		exit 2
	fi
}

# third_party_exception_files prints each listed image's exceptions file once (two tags of one
# repository share it), after third_party_read.
third_party_exception_files() {
	printf '%s' "$third_party_images" | while IFS= read -r tp_image; do
		third_party_exceptions "$tp_image"
	done | sort -u
}

third_party_require() {
	case "
$third_party_images" in
	*"
$2
"*) return 0 ;;
	esac
	echo "$third_party_who: $1 is '$2', which is not exactly a reference in $third_party_list (the images the release gate scans); set it to one of these, or unset it for the default, and check an old .env for a bare tag:" >&2
	printf '%s' "$third_party_images" | sed 's/^/  /' >&2
	echo "$third_party_who: $third_party_stopped" >&2
	exit 2
}
