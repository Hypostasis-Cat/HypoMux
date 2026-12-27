#!/bin/sh
# Install only after approving the device. No root, firewall or SSH changes.
set -eu
umask 077

fail() {
    printf '%s\n' "$1" >&2
    exit 1
}

[ "$(id -u)" -ne 0 ] || fail '请在专用的普通用户账户中安装。'
: "${HOME:?missing HOME}"
cd "$HOME/hypomux-gateway" || fail '请把文件放在 ~/hypomux-gateway。'
[ -x ./hypomux-server ] || fail '请先为 hypomux-server 添加执行权限。'
[ -f ./hypomux-gateway.service ] || fail '缺少 hypomux-gateway.service。'
[ -f ./gateway-data/device.pem ] || fail '请先用 approve 批准客户端设备。'
./hypomux-server profile >/dev/null
systemctl --user show --property=Version >/dev/null || fail '用户级 systemd 不可用，可直接执行 ./hypomux-server gateway。'

units="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
unit="$units/hypomux-gateway.service"
mkdir -p "$units"
[ ! -e "$unit" ] && [ ! -L "$unit" ] || fail '已有服务文件，未覆盖。请用 systemctl --user status hypomux-gateway 检查现有服务。'
(set -C; cat ./hypomux-gateway.service >"$unit")
systemctl --user daemon-reload
systemctl --user enable --now hypomux-gateway.service
systemctl --user status --no-pager hypomux-gateway.service
