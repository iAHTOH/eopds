#!/bin/sh
# Точка входа контейнера piper: при первом запуске скачивает голос(а) и
# поднимает HTTP-сервер синтеза.
#
# Переменные окружения:
#   PIPER_VOICE         основной голос, он же голос по умолчанию (ru_RU-irina-medium)
#   PIPER_EXTRA_VOICES  дополнительные голоса через пробел (пусто — только основной)
#   PIPER_DATA_DIR      каталог с моделями (по умолчанию /voices)
#   PIPER_PORT          порт HTTP API (по умолчанию 5000)
set -e

DATA_DIR="${PIPER_DATA_DIR:-/voices}"
VOICE="${PIPER_VOICE:-ru_RU-irina-medium}"
PORT="${PIPER_PORT:-5000}"

mkdir -p "$DATA_DIR"

# Голос — это пара файлов: <id>.onnx и <id>.onnx.json. Наличие .onnx
# считаем признаком того, что скачивание уже прошло.
for v in $VOICE ${PIPER_EXTRA_VOICES:-}; do
  if [ ! -f "$DATA_DIR/$v.onnx" ]; then
    echo "piper: скачиваю голос $v"
    python3 -m piper_tts.download_voices --data-dir "$DATA_DIR" "$v"
  fi
done

exec python3 -m piper_tts.http_server \
  --host 0.0.0.0 \
  --port "$PORT" \
  --data-dir "$DATA_DIR" \
  -m "$VOICE"
