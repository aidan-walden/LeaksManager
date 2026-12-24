#!/bin/sh
# Makes the app show up in application menus right away.
if command -v update-desktop-database >/dev/null 2>&1; then
	update-desktop-database -q /usr/share/applications
fi
