#!/bin/sh
# Render mounts Secret Files under /etc/secrets. Keep Render's service-provided
# port and Blueprint-managed Redis URL authoritative when loading this file.
load_render_env() {
	secret_env_file="${RENDER_SECRET_ENV_FILE:-/etc/secrets/.env}"
	[ -f "$secret_env_file" ] || return 0

	render_port="${PORT:-}"
	render_redis_url="${REDIS_URL:-}"
	while IFS= read -r line || [ -n "$line" ]; do
		line=$(printf '%s' "$line" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//; s/\r$//')
		case "$line" in
			''|\#*) continue ;;
			*=*) key=${line%%=*}; value=${line#*=} ;;
			*) continue ;;
		esac
		case "$key" in
			[A-Za-z_]* ) ;;
			*) continue ;;
		esac
		case "$key" in
			*[!A-Za-z0-9_]*) continue ;;
		esac
		case "$value" in
			\"*\") value=${value#\"}; value=${value%\"} ;;
			\'*\') value=${value#\'}; value=${value%\'} ;;
		esac
		value=$(printf '%s' "$value" | sed 's/\\:/:/g')
		export "$key=$value"
	done < "$secret_env_file"

	[ -z "$render_port" ] || PORT="$render_port"
	[ -z "$render_redis_url" ] || REDIS_URL="$render_redis_url"
	export PORT REDIS_URL
}
