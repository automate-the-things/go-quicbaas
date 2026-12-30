# go-trusted-platform lane image: the published worker plus the image, TPM, AVR and QEMU tools go-trusted-platform's builds and tests run.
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
      file cpio zstd lz4 lzop libarchive-tools 7zip zip xxd xorriso syslinux-utils \
      qemu-utils parted fdisk gdisk dosfstools e2fsprogs mtools squashfs-tools \
      swtpm swtpm-tools tpm2-tools device-tree-compiler sbsigntool wget fakeroot \
      busybox kmod bison flex bc cmake ninja-build gnupg uuid-runtime iproute2 \
      netcat-openbsd bind9-dnsutils chrpath diffstat gawk socat gcc-avr \
      binutils-avr avr-libc simavr gcovr qemu-system-arm qemu-system-misc \
      qemu-system-x86 \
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
RUN set -eu; \
    for tool in file cpio zstd lz4 lzop bsdtar 7z zip xxd xorriso isohybrid \
        qemu-img parted sfdisk sgdisk mkfs.vfat mkfs.ext4 mcopy mksquashfs \
        swtpm swtpm_setup tpm2_getcap dtc sbsign wget fakeroot busybox depmod \
        bison flex bc cmake ninja gpg uuidgen ip nc dig chrpath diffstat gawk \
        socat avr-gcc avr-objcopy simavr gcovr qemu-system-aarch64 \
        qemu-system-avr qemu-system-x86_64; do \
      command -v "$tool" >/dev/null || { echo "$tool is not on the PATH" >&2; exit 1; }; \
    done; \
    test -f /usr/lib/avr/include/avr/io.h
USER 1000:1000
LABEL io.quicbaas.worker.project="go-trusted-platform"
