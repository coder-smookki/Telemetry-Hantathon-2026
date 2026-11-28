#!/bin/sh
# Запускает nats-server с deploy/nats/nats.conf. Не запускается, если пароль
# одного из пользователей пуст: незаданная переменная не становится пустым
# паролем.
set -eu
: "${TRANSITLAB_NATS_ADMIN_PASSWORD:?is not set}"
: "${TRANSITLAB_NATS_API_PASSWORD:?is not set}"
: "${TRANSITLAB_NATS_INGEST_PASSWORD:?is not set}"
exec nats-server -c /etc/nats/nats.conf "$@"
