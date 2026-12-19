#!/bin/bash
# Copyright (C) 2026 Open Containers Authors
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#   http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

set -xEeuo pipefail

# shellcheck source=./script/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"

# By default, rebuild the Rust standard library without backtrace support
# (which makes libpathrs significantly smaller). To disable this, set
# LIBPATHRS_LIBSTD_NO_BACKTRACE="". Note that this is not possible when
# cross-compiling (i.e. for release builds), as there is no prebuilt libstd
# for musl targets in Debian, and build_unwind_stub relies on it.
: "${LIBPATHRS_LIBSTD_NO_BACKTRACE=1}"

PLATFORM="$(get_platform)"

# Cross-compiled libraries are used for static (release) builds against musl
# (see set_cross_vars in lib.sh). The exception is 386, which is not released,
# and is only used by CI to check that runc builds on 32-bit.
declare -A GOARCH_TO_RUST_TARGET=(
	["386"]=i686-unknown-linux-gnu
	["amd64"]=x86_64-unknown-linux-musl
	["arm64"]=aarch64-unknown-linux-musl
	["armel"]=armv5te-unknown-linux-musleabi
	["armhf"]=armv7-unknown-linux-musleabihf
	["ppc64le"]=powerpc64le-unknown-linux-musl
	["riscv64"]=riscv64gc-unknown-linux-musl
	["s390x"]=s390x-unknown-linux-musl
)

declare -A RUST_TARGET_TO_CC=(
	["i686-unknown-linux-gnu"]="i686-${PLATFORM}-gcc"
	["x86_64-unknown-linux-musl"]="x86_64-${PLATFORM}-gcc"
	["aarch64-unknown-linux-musl"]="aarch64-${PLATFORM}-gcc"
	["armv5te-unknown-linux-musleabi"]="arm-${PLATFORM}eabi-gcc"
	["armv7-unknown-linux-musleabihf"]="arm-${PLATFORM}eabihf-gcc"
	["powerpc64le-unknown-linux-musl"]="powerpc64le-${PLATFORM}-gcc"
	["riscv64gc-unknown-linux-musl"]="riscv64-${PLATFORM}-gcc"
	["s390x-unknown-linux-musl"]="s390x-${PLATFORM}-gcc"
)

# sha256 checksums for libpathrs release tarballs.
declare -A LIBPATHRS_SHA256=(
	["0.2.5"]=f8f4a9419eb839cd5decbd120b65f0495bf6eac07155477fe39a8c2a23da589d
	["0.2.6"]=7b1e3a2c3cc0bd9f94187edbb6d1ba9737deb2bf7f724df1ee37653ea405b2b0
	["0.2.7"]=a9ea171854601347b9472394ee003313a6b765e304843b37e05ddfef9ae1a595
)

function generate_cargo_config() {
	for rust_target in "${GOARCH_TO_RUST_TARGET[@]}"; do
		local target_gcc="${RUST_TARGET_TO_CC[$rust_target]}"

		# Based on <https://wiki.debian.org/Rust#Crosscompiling>.
		cat <<-EOF
			[target.$rust_target]
			linker = "$target_gcc"
		EOF
	done
}

# build_unwind_stub builds a static library with stubs for the unwinder
# functions which libpathrs.a (or, rather, the Rust standard library in it)
# refers to.
#
# A static binary needs an unwinder to link against, and the one that comes
# with the gcc cross-compilers (libgcc_eh) can't be used with musl, as it is
# built for glibc (and needs _dl_find_object). A real one is not needed,
# though: libpathrs is built with panic=abort, and the standard library
# without backtrace support, so nothing ever starts unwinding, and the only
# references left are those from the personality routine, which can only be
# called by an unwinder. Should something else be needed, linking will fail.
#
# This is not needed for 32-bit ARM targets, where the unwinder from libgcc
# works with musl.
#
# Parameters:
#  $1 -- C compiler.
#  $2 -- output file.
function build_unwind_stub() {
	local cc="$1" out="$2"
	local obj
	obj="$(mktemp --suffix=.o)"
	"$cc" -O2 -c -x c - -o "$obj" <<-EOF
		#define STUB(f) void f(void) { __builtin_trap(); }
		STUB(_Unwind_GetDataRelBase)
		STUB(_Unwind_GetIPInfo)
		STUB(_Unwind_GetLanguageSpecificData)
		STUB(_Unwind_GetRegionStart)
		STUB(_Unwind_GetTextRelBase)
		STUB(_Unwind_SetGR)
		STUB(_Unwind_SetIP)
	EOF
	rm -f "$out"
	ar rcs "$out" "$obj"
	rm -f "$obj"
}

# Due to libpathrs being MPLv2/LGPLv3 we must include its sources, so
# download, install and build against it.
# Parameters:
#  $1 -- libpathrs version to download and build.
#  $2 -- destination directory.
#  $@ -- additional architectures to cross-compile for (optional)
function build_libpathrs() {
	local ver="$1"
	shift
	local dest="$1"
	shift
	local go_arches=("$@")
	local tar="libpathrs-${ver}.tar.xz"

	# Download, check, and extract.
	curl -fsSL --retry 5 --remote-name-all \
		"https://github.com/cyphar/libpathrs/releases/download/v${ver}/${tar}"{,.asc}
	sha256sum --strict --check - <<<"${LIBPATHRS_SHA256[${ver}]} *${tar}"

	local srcdir
	srcdir="$(mktemp -d)"
	tar xf "$tar" -C "$srcdir"
	pushd "$srcdir/libpathrs-$ver" || return

	# Use cargo-auditable if available.
	if cargo auditable --version &>/dev/null; then
		export CARGO="cargo auditable"
	fi
	local extra_cargo_flags=("--locked")

	if [ -n "$LIBPATHRS_LIBSTD_NO_BACKTRACE" ]; then
		local rust_src
		rust_src="$(rustc --print sysroot)/lib/rustlib/src/rust/library"
		if ! [ -d "$rust_src" ]; then
			echo "LIBPATHRS_LIBSTD_NO_BACKTRACE requires rust-src ($rust_src missing)." >&2
			echo "Install it (rustup component add rust-src, or the distro rust-src package)," >&2
			echo "or set LIBPATHRS_LIBSTD_NO_BACKTRACE= to disable." >&2
			return 1
		fi
		# Allow the use of -Zbuild-std with stable Rust.
		export RUSTC_BOOTSTRAP=1
		export LIBPATHRS_LIBSTD_NO_BACKTRACE
	fi

	# If we are being asked to install this in a system library directory
	# (i.e., --prefix=/usr or something similar), the correct place to put
	# libpathrs.so depends very strongly on the distro we are running on, and
	# detecting this in a generic way is quite difficult.
	#
	# The simplest solution is to use a disto-packaged binary to detect where
	# libc.so is installed and use the same import path, so we look at
	# /proc/self/maps and parse out the parent directory of the libc.so being
	# used.
	local native_libdir libdir=
	native_libdir="$(awk '$NF ~ /\/libc([.-].*)?\.so/ { print $NF }' /proc/self/maps |
		sort -u | head -n1 | xargs dirname)"
	if [[ "$native_libdir" == "$dest/"* ]]; then
		libdir="$native_libdir"
	fi

	# Install native version for Dockerfile builds.
	make \
		EXTRA_CARGO_FLAGS="${extra_cargo_flags[*]}" \
		release
	./install.sh \
		--prefix="$dest" \
		--libdir="$libdir"
	cargo clean

	local cargo_config
	cargo_config="$(mktemp --tmpdir runc-libpathrs-cargo.toml.XXXXXX)"
	# shellcheck disable=SC2064 # We want to resolve the path here.
	trap "rm -f '$cargo_config'" EXIT

	# Only use the cross-compile config when we actually need to cross-compile.
	# RedHat-based distros insist on calling their targets "$ARCH-redhat-linux"
	# which breaks our above logic, but we don't ever need to cross-compile on
	# RedHat distros so we can ignore this.
	generate_cargo_config >"$cargo_config"
	extra_cargo_flags+=("--config=$cargo_config")

	for go_arch in "${go_arches[@]}"; do
		local rust_target="${GOARCH_TO_RUST_TARGET[$go_arch]}"
		local cargo_flags=("${extra_cargo_flags[@]}" "--target=$rust_target")
		local make_target=release install_flags=()
		if [[ "$rust_target" == *-musl* ]]; then
			# Only a static library is needed for static (release) builds.
			# Building a shared library would also require libgcc_s for musl.
			# Since this is not "make release", add --release explicitly.
			make_target=target/release/libpathrs.a
			cargo_flags+=("--release")
			install_flags=(--disable-shared)
		fi
		make \
			EXTRA_CARGO_FLAGS="${cargo_flags[*]}" \
			"$make_target"
		./install.sh \
			--rust-target="$rust_target" \
			--prefix="$dest/$go_arch" \
			"${install_flags[@]}"
		if [[ "$rust_target" == *-musl ]]; then
			# Not needed for *-musleabi* targets, see build_unwind_stub.
			build_unwind_stub "${RUST_TARGET_TO_CC[$rust_target]}" "$dest/$go_arch/lib/libunwind.a"
			sed -i 's/^Libs: .*/& -lunwind/' "$dest/$go_arch/lib/pkgconfig/pathrs.pc"
		fi
		cargo clean
	done

	# Place the source tarball to $dest/src.
	popd || return
	mkdir -p "$dest"/src
	mv "$tar"{,.asc} "$dest"/src
}

if [ $# -lt 2 ]; then
	echo "Usage: $0 <version> <dest-dir> [<extra-arch> ...]" >&2
	exit 1
fi

build_libpathrs "$@"
