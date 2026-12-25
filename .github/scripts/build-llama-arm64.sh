#!/usr/bin/env bash
# Cross-compile llama.cpp arm64 shared libraries in ubuntu:22.04 so they stay
# compatible with glibc 2.34 / GLIBCXX_3.4.30 (Debian 12, Ubuntu 22.04).
set -euo pipefail

if [[ $# -ne 2 ]]; then
    echo "usage: $0 <llama-src.tar.gz> <output-dir>" >&2
    exit 2
fi

src_archive=$(realpath "$1")
if [[ ! -f "$src_archive" ]]; then
    echo "llama.cpp source archive not found: $1" >&2
    exit 1
fi
output_dir=$(realpath -m "$2")
mkdir -p "$output_dir"

# Multi-arch manifest index for ubuntu:22.04.
image="ubuntu:22.04@sha256:f8094bc50f643efc04935a4bc01e4050c7e117cfaefc6653c8215aa876f7762f"

docker run --rm --platform linux/amd64 \
    -v "${src_archive}:/src.tar.gz:ro" \
    -v "${output_dir}:/out" \
    "$image" \
    bash -euo pipefail -c '
export DEBIAN_FRONTEND=noninteractive

dpkg --add-architecture arm64
sed -i -E "s|^deb (https?://)|deb [arch=amd64] \1|" /etc/apt/sources.list
cat >/etc/apt/sources.list.d/arm64-ports.list <<EOF
deb [arch=arm64] http://ports.ubuntu.com/ubuntu-ports jammy main restricted universe multiverse
deb [arch=arm64] http://ports.ubuntu.com/ubuntu-ports jammy-updates main restricted universe multiverse
deb [arch=arm64] http://ports.ubuntu.com/ubuntu-ports jammy-security main restricted universe multiverse
EOF

cat >/etc/apt/apt.conf.d/80retries <<EOF
Acquire::Retries "3";
Acquire::http::Timeout "30";
Acquire::https::Timeout "30";
EOF

apt-get update -qq
apt-get install -y -qq --no-install-recommends ca-certificates curl gnupg

# Ubuntu 22.04 lacks glslc and current Vulkan/SPIR-V headers; install them from LunarG.
curl -fsSL --retry 2 --retry-all-errors --retry-delay 5 --connect-timeout 30 --max-time 60 \
    https://packages.lunarg.com/lunarg-signing-key-pub.asc -o /tmp/lunarg.asc
echo "aa1c3c29673140e77f0d6a9aaeed5d9b5621e305ead51c59fae4458bbb4df92b  /tmp/lunarg.asc" | sha256sum -c -
gpg --dearmor -o /usr/share/keyrings/lunarg.gpg /tmp/lunarg.asc
echo "deb [arch=amd64 signed-by=/usr/share/keyrings/lunarg.gpg] https://packages.lunarg.com/vulkan jammy main" \
    >/etc/apt/sources.list.d/lunarg-vulkan-jammy.list

apt-get update -qq
apt-get install -y -qq --no-install-recommends \
    cmake ninja-build pkg-config g++ \
    gcc-12-aarch64-linux-gnu g++-12-aarch64-linux-gnu \
    shaderc vulkan-headers spirv-headers \
    libssl-dev:arm64 libvulkan1:arm64

mkdir -p /tmp/src
tar -xzf /src.tar.gz -C /tmp/src --strip-components=1

# GCC 12 does not support the SME flags required by the two armv9.2 variants.
sed -i "/ggml_add_cpu_backend_variant(armv9\.2_/d" /tmp/src/ggml/src/CMakeLists.txt

cmake -S /tmp/src -B /tmp/build -G Ninja \
    -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_RPATH="\$ORIGIN" \
    -DCMAKE_BUILD_WITH_INSTALL_RPATH=ON \
    -DGGML_BACKEND_DL=ON \
    -DGGML_NATIVE=OFF \
    -DGGML_CPU_ALL_VARIANTS=ON \
    -DGGML_VULKAN=ON \
    -DLLAMA_BUILD_EXAMPLES=OFF \
    -DLLAMA_BUILD_TESTS=OFF \
    -DLLAMA_BUILD_TOOLS=ON \
    -DLLAMA_BUILD_SERVER=ON \
    -DLLAMA_OPENSSL=ON \
    -DCMAKE_SYSTEM_NAME=Linux \
    -DCMAKE_SYSTEM_PROCESSOR=aarch64 \
    -DCMAKE_C_COMPILER=aarch64-linux-gnu-gcc-12 \
    -DCMAKE_CXX_COMPILER=aarch64-linux-gnu-g++-12 \
    -DCMAKE_LIBRARY_ARCHITECTURE=aarch64-linux-gnu \
    -DOPENSSL_ROOT_DIR=/usr \
    -DOPENSSL_CRYPTO_LIBRARY=/usr/lib/aarch64-linux-gnu/libcrypto.so \
    -DOPENSSL_SSL_LIBRARY=/usr/lib/aarch64-linux-gnu/libssl.so \
    -DOPENSSL_INCLUDE_DIR=/usr/include \
    -DVulkan_GLSLC_EXECUTABLE=/usr/bin/glslc \
    -DVulkan_INCLUDE_DIR=/usr/include \
    -DVulkan_LIBRARY=/usr/lib/aarch64-linux-gnu/libvulkan.so.1

cmake --build /tmp/build --target llama-common mtmd ggml -j "$(nproc)"

for lib in libmtmd.so.1 libllama.so.1 libllama-common.so.1 libggml.so.1 libggml-base.so.1 libggml-vulkan.so; do
    cp -L "/tmp/build/bin/${lib}" "/out/${lib}"
done
shopt -s nullglob
cpu_libs=(/tmp/build/bin/libggml-cpu-*.so)
if [[ ${#cpu_libs[@]} -eq 0 ]]; then
    echo "no libggml-cpu-*.so built" >&2
    exit 1
fi
for lib in "${cpu_libs[@]}"; do
    cp -L "$lib" "/out/$(basename "$lib")"
done
cp /tmp/src/LICENSE /out/llama.cpp-LICENSE
'
