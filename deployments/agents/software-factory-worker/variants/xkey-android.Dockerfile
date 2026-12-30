# xkey-android lane image: the published worker plus the Kotlin language server.
ARG BASE=ghcr.io/automate-the-things/quicbaas-software-factory-worker:current
FROM ${BASE}
USER root
# The apt cache, when a local build passes it as the devcache_apt_proxy secret;
# the published build passes none and the RUN reaches the mirrors directly.
RUN --mount=type=secret,id=devcache_apt_proxy \
    if [ -s /run/secrets/devcache_apt_proxy ]; then { printf 'Acquire::http::Proxy "'; cat /run/secrets/devcache_apt_proxy; printf '";\n'; } > /etc/apt/apt.conf.d/99devcache-proxy; fi \
 && apt-get -o Acquire::ForceIPv4=true update \
 && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::ForceIPv4=true upgrade -y \
 && DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::ForceIPv4=true install -y --no-install-recommends \
      ca-certificates curl \
 && for floor in \
      libkrb5-3=1.21.3-5+deb13u2 libgssapi-krb5-2=1.21.3-5+deb13u2 libk5crypto3=1.21.3-5+deb13u2 \
      libkrb5support0=1.21.3-5+deb13u2 libgssrpc4t64=1.21.3-5+deb13u2 libkadm5clnt-mit12=1.21.3-5+deb13u2 \
      libkadm5srv-mit12=1.21.3-5+deb13u2 libkdb5-10t64=1.21.3-5+deb13u2 libkrb5-dev=1.21.3-5+deb13u2 \
      krb5-multidev=1.21.3-5+deb13u2 linux-libc-dev=6.12.118-1 \
      libwebkit2gtk-4.1-0=2.54.3-1~deb13u1 libjavascriptcoregtk-4.1-0=2.54.3-1~deb13u1 \
      libwebkit2gtk-4.1-dev=2.54.3-1~deb13u1 libjavascriptcoregtk-4.1-dev=2.54.3-1~deb13u1 \
      gir1.2-webkit2-4.1=2.54.3-1~deb13u1 gir1.2-javascriptcoregtk-4.1=2.54.3-1~deb13u1; do \
      pkg="${floor%%=*}"; min="${floor#*=}"; \
      v="$(dpkg-query -W -f='${Version}' "$pkg" 2>/dev/null || true)"; \
      [ -n "$v" ] || continue; \
      dpkg --compare-versions "$v" ge "$min" || { echo "$pkg $v is below its fixed version $min" >&2; exit 1; }; \
    done \
 && rm -f /etc/apt/apt.conf.d/99devcache-proxy \
 && rm -rf /var/lib/apt/lists/*
# JetBrains publishes the sha256 beside the archive. Its builds expire some
# weeks after release, so a bump takes the latest kotlin-lsp release.
ARG KOTLIN_LSP_VERSION=271.3588.0
ARG KOTLIN_LSP_SHA256=0232cf959ff59e138c7ce2e8665018ca4622cad1088d63aa727e5b4f6ce73717
# Serena's ls_path names a wrapper: the JVM takes user.home from the password
# database, not from HOME, and a session's HOME is not the agent user's own.
# The settings check runs under a temporary HOME and SERENA_HOME: a run against
# the image's own would leave a generated serena_config.yml, with its random
# auth_secret, in the image.
RUN set -eux; \
    image_serena_home="$SERENA_HOME"; \
    fresh_home="$(mktemp -d)"; \
    mkdir -p "$fresh_home/.serena"; \
    export HOME="$fresh_home" SERENA_HOME="$fresh_home/.serena"; \
    dir=/opt/serena/language-servers/kotlin; \
    archive="kotlin-server-${KOTLIN_LSP_VERSION}.tar.gz"; \
    mkdir -p "$dir"; \
    curl -fsSL --retry 3 -o "/tmp/$archive" \
        "https://download.jetbrains.com/language-server/kotlin-server/${KOTLIN_LSP_VERSION}/$archive"; \
    python3 -c 'import hashlib, sys; h = hashlib.sha256(open(sys.argv[1], "rb").read()).hexdigest(); h == sys.argv[2] or sys.exit("sha256 " + h + " is not the pinned " + sys.argv[2])' "/tmp/$archive" "${KOTLIN_LSP_SHA256}"; \
    tar -xzf "/tmp/$archive" -C "$dir"; \
    rm -f "/tmp/${archive:?}"; \
    test -x "$dir/kotlin-server-${KOTLIN_LSP_VERSION}/bin/intellij-server"; \
    mkdir -p "$dir/bin"; \
    launcher="$dir/bin/intellij-server"; \
    printf '#!/bin/sh\nJAVA_TOOL_OPTIONS="-Duser.home=$HOME${JAVA_TOOL_OPTIONS:+ $JAVA_TOOL_OPTIONS}" exec %s "$@"\n' \
        "$dir/kotlin-server-${KOTLIN_LSP_VERSION}/bin/intellij-server" > "${launcher:?}"; \
    chmod -R a+rX "$dir"; \
    chmod a+rx "$launcher"; \
    printf '  kotlin:\n    ls_path: %s\n' "$launcher" >> /etc/serena/ls_specific_settings.yml; \
    serena_python=/opt/uv/tools/serena-agent/bin/python; \
    "$serena_python" -c 'import os, sys, serena; template = os.path.join(os.path.dirname(serena.__file__), "resources", "serena_config.template.yml"); text = open(template).read(); line = "\n  cpp:\n    ls_path: /usr/local/bin/clangd\n"; text.count(line) == 1 or sys.exit("serena config template " + template + " no longer ends its ls_specific_settings with the cpp entry; re-check"); open(template, "w").write(text.replace(line, line + "  kotlin:\n    ls_path: " + sys.argv[1] + "\n"))' "$launcher"; \
    "$serena_python" -c 'import json, sys; from ruamel.yaml import YAML; from serena.config.serena_config import SerenaConfig; want = YAML(typ="safe").load(open("/etc/serena/ls_specific_settings.yml"))["ls_specific_settings"]; got = json.loads(json.dumps(SerenaConfig.from_config_file().ls_specific_settings)); got == want or sys.exit("a fresh HOME does not inherit the language-server settings: " + json.dumps(got)); "kotlin" in got or sys.exit("no kotlin entry")'; \
    rm -rf "${fresh_home:?}"; \
    test "$(ls -A "$image_serena_home")" = "language_servers"
USER 1000:1000
LABEL io.quicbaas.worker.project="xkey-android" \
      io.quicbaas.worker.languages="go python typescript bash yaml markdown cpp rust ruby kotlin"
