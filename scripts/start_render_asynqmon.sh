#!/bin/sh
set -eu

. /app/scripts/load_render_env.sh
load_render_env
exec /app/dekho-asynqmon
