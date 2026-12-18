#!/bin/sh
# Installs soloist-hub for the current user from this unpacked release: no root needed.
#   ./install.sh              install, or upgrade in place
#   ./install.sh --uninstall  remove the binary and units; keeps your data
# Files: ~/.local/bin/soloist-hub, ~/.config/systemd/user/{soloist-hub,soloist}.service and
# soloist-hub-expiry.{service,timer}, data in ~/.local/share/soloist-hub. Soloist itself is
# never downloaded here: get it from developer.spotify.com (README).
set -eu

here=$(cd "$(dirname "$0")" && pwd)
bin=$HOME/.local/bin
data=$HOME/.local/share # the units use %h/.local/share, so not $XDG_DATA_HOME
units=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
all="soloist-hub.service soloist.service soloist-hub-expiry.service soloist-hub-expiry.timer"

say() { printf '%s\n' "$*"; }
die() {
	printf 'install.sh: %s\n' "$*" >&2
	exit 1
}

[ "$(id -u)" -ne 0 ] || die "run this as your own user, not root: everything goes into your home folder"
if ! command -v systemctl >/dev/null 2>&1 || ! systemctl --user show-environment >/dev/null 2>&1; then
	die "soloist-hub needs systemd user services (systemctl --user), see Supported systems in README.md"
fi

if [ "${1:-}" = "--uninstall" ]; then
	systemctl --user disable --now soloist-hub-expiry.timer soloist-hub.service soloist.service 2>/dev/null || true
	for u in $all; do rm -f "$units/$u"; done
	for u in soloist-hub soloist; do
		rm -f "$units/$u.service.d/apparmor-userns.conf"
		rmdir "$units/$u.service.d" 2>/dev/null || true # only if you added no drop-ins of your own
	done
	rm -f "$bin/soloist-hub"
	systemctl --user daemon-reload
	say "Removed soloist-hub and its units (Soloist's service is stopped too)."
	say "Kept: $data/soloist-hub (history, keys, certificates), your own drop-ins, and Soloist ($bin/soloist, $data/soloist)."
	exit 0
fi
[ $# -eq 0 ] || die "usage: ./install.sh [--uninstall]"

[ -f "$here/soloist-hub" ] && [ -d "$here/systemd" ] || die "run it from the unpacked release folder"
"$here/soloist-hub" version >/dev/null 2>&1 || die "this soloist-hub doesn't run here: is it the build for $(uname -m)?"
case $(getconf GNU_LIBC_VERSION 2>/dev/null || true) in
"glibc 2."*)
	v=$(getconf GNU_LIBC_VERSION)
	minor=${v#glibc 2.}
	[ "${minor%%.*}" -ge 38 ] || say "warning: $v is older than 2.38: Soloist won't run here (the hub would)"
	;;
*) say "warning: no glibc here (musl?): Soloist won't run on this system (the hub would)" ;;
esac

install -d -m 700 "$data/soloist-hub" "$data/soloist" "$HOME/.cache/soloist" # the units bind these
install -d "$bin" "$units"
install -m 755 "$here/soloist-hub" "$bin/soloist-hub.new"
mv -f "$bin/soloist-hub.new" "$bin/soloist-hub" # a running hub keeps its old file until restarted
for u in $all; do
	rm -f "$units/$u" # may be a `systemctl link` symlink into a source checkout: never write through it
	install -m 644 "$here/systemd/$u" "$units/$u"
done

# Ubuntu's AppArmor stops the units' sandbox from starting (docs/security.md §6).
if [ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null || true)" = 1 ]; then
	for u in soloist-hub soloist; do
		install -d "$units/$u.service.d"
		install -m 644 "$here/systemd/apparmor-userns.conf" "$units/$u.service.d/apparmor-userns.conf"
	done
	say "note: AppArmor limits user namespaces here (Ubuntu), so the units run with a reduced sandbox (README, Supported systems)."
fi

[ -f "$data/soloist-hub/tls/server.pem" ] || "$bin/soloist-hub" cert init

systemctl --user daemon-reload
systemctl --user reenable soloist-hub.service soloist-hub-expiry.timer
systemctl --user restart soloist-hub.service # starts it, or picks up the new binary
systemctl --user start soloist-hub-expiry.timer
if [ -x "$bin/soloist" ]; then
	systemctl --user reenable soloist.service
	systemctl --user start soloist.service # no-op if it's playing: an upgrade doesn't interrupt the music
	next="Check everything: soloist-hub doctor"
else
	next="Next: install Soloist from developer.spotify.com and store its API key (README, step 1), then: systemctl --user enable --now soloist && soloist-hub doctor"
fi

say "Installed soloist-hub $("$bin/soloist-hub" version)."
case ":$PATH:" in *":$bin:"*) ;; *) say "note: $bin isn't on your PATH; add it, or run $bin/soloist-hub" ;; esac
say "Dashboard: https://127.0.0.1:8443 (trust $data/soloist-hub/tls/ca.pem); pair a browser: soloist-hub pair -scopes read,control,volume"
say "$next"
