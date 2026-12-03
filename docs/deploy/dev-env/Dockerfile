# dev-env: среда разработки eopds на NAS (OMV -> Services -> Compose -> Dockerfiles).
#
# База - официальный dev-образ с Go/git/gcc/make/python3.
# Сверху добавляем то, чего нет, но нужно:
#   - python3-pip/venv + частые библиотеки (правка текста, скрипты);
#   - GitHub CLI `gh` (свежий, из официального репозитория);
#   - мелкие утилиты (jq, tree, ripgrep).
#
# Принцип "чистоты": образ переживает recreate - повторно собирать не нужно.
# Секреты (токен GH) НЕ запекаем: передаём в рантайме через GH_TOKEN.
FROM mcr.microsoft.com/devcontainers/go:latest

ARG DEBIAN_FRONTEND=noninteractive

# --- Python: pip, venv, популярные библиотеки -------------------------------
RUN apt-get update \
 && apt-get -y install --no-install-recommends \
      python3-pip \
      python3-venv \
      python3-yaml \
      python3-regex \
 && apt-get clean && rm -rf /var/lib/apt/lists/*

# --- GitHub CLI (официальный репозиторий, свежая версия) --------------------
RUN mkdir -p -m 755 /etc/apt/keyrings \
 && curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
      -o /etc/apt/keyrings/githubcli-archive-keyring.gpg \
 && chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg \
 && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
      > /etc/apt/sources.list.d/github-cli.list \
 && apt-get update \
 && apt-get -y install --no-install-recommends gh \
 && apt-get clean && rm -rf /var/lib/apt/lists/*

# --- Утилиты ----------------------------------------------------------------
RUN apt-get update \
 && apt-get -y install --no-install-recommends \
      jq \
      tree \
      ripgrep \
 && apt-get clean && rm -rf /var/lib/apt/lists/*

# --- Git: использовать gh как credential helper для github.com -------------
# Тогда `git clone/push https://github.com/...` берёт токен из GH_TOKEN (см. compose).
# --system: настройка в /etc/gitconfig - часть образа, переживает recreate.
RUN git config --system credential.https://github.com.helper '!gh auth git-credential' \
 && git config --system credential.https://gist.github.com.helper '!gh auth git-credential'

# --- Go: кэши на томе (см. compose: /go) ------------------------------------
ENV GOPATH=/go \
    GOCACHE=/go/.cache/go-build \
    GOFLAGS=-modcacherw

# --- Проверка инструментов при сборке (упадём сразу, если чего-то нет) ------
RUN go version && git --version && python3 --version && pip3 --version && gh --version

WORKDIR /workspaces
