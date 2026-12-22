# Сервер синтеза речи Piper (piper1-gpl): HTTP API /synthesize, /voices, /info, /health.
#
# Голоса лежат в томе /voices и скачиваются при первом запуске контейнера
# (нужен доступ в интернет к huggingface.co). EOPDS обращается к сервису по
# адресу http://piper:5000, если контейнеры в одной сети Compose.
FROM python:3.12-slim

# Версию можно закрепить аргументом сборки: --build-arg PIPER_VERSION=1.9.2
ARG PIPER_VERSION=1.9.2

RUN pip install --no-cache-dir "piper-tts[http]==${PIPER_VERSION}"

COPY entrypoint.sh /usr/local/bin/piper-entrypoint
RUN chmod +x /usr/local/bin/piper-entrypoint

EXPOSE 5000
ENTRYPOINT ["/usr/local/bin/piper-entrypoint"]
