#!/bin/sh
# Render mounts Secret Files under /etc/secrets. Keep Render's service-provided
# port and Blueprint-managed Redis URL authoritative when loading this file.
load_render_env() {
	secret_env_file="${RENDER_SECRET_ENV_FILE:-/etc/secrets/.env}"
	[ -f "$secret_env_file" ] || return 0

	render_port="${PORT:-}"
	render_redis_url="${REDIS_URL:-}"
	set -a
	. "$secret_env_file"
	set +a

	[ -z "$render_port" ] || PORT="$render_port"
	[ -z "$render_redis_url" ] || REDIS_URL="$render_redis_url"
	export PORT REDIS_URL
}
