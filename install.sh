#!/usr/bin/env bash
# Copyright 2026 Google LLC
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.


# install.sh - Selene Installer
# 1. Downloads prebuilt release binary (via GoReleaser from GitHub)
# 2. Or explicitly compiles via 'go install' (--build)

set -euo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
BOLD='\033[1m'
NC='\033[0m' # No Color

REPO="danicat/selene"
VERSION="latest"
BUILD_FROM_SOURCE="false"

print_usage() {
  cat << 'EOF'
Selene Installer

Usage:
  install.sh [options]
  curl -fsSL https://raw.githubusercontent.com/danicat/selene/main/install.sh | bash -s -- [options]

Options:
  -v, --version <v>        Target Selene release version (Default: latest)
      --build              Build from source via 'go install' instead of prebuilt binary
  -h, --help               Show this help message

Examples:
  ./install.sh                      # Install prebuilt binary for current OS/Arch
  ./install.sh -v v0.3.0            # Install specific version
  ./install.sh --build              # Build from source via 'go install'
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    -h|--help)
      print_usage
      exit 0
      ;;
    --build)
      BUILD_FROM_SOURCE="true"
      shift
      ;;
    -v|--version)
      VERSION="$2"
      shift 2
      ;;
    *)
      echo -e "${RED}Unknown option: $1${NC}"
      print_usage
      exit 1
      ;;
  esac
done

echo -e "${BLUE}===============================================${NC}"
echo -e "${BLUE}           Selene Installer                    ${NC}"
echo -e "${BLUE}===============================================${NC}"
echo -e "Version: ${BOLD}${VERSION}${NC}"
echo ""

# Determine target install directory for binary
GOPATH_BIN=""
if command -v go &> /dev/null; then
  GOBIN="$(go env GOBIN)"
  if [ -n "${GOBIN}" ]; then
    INSTALL_BIN_DIR="${GOBIN}"
  else
    INSTALL_BIN_DIR="$(go env GOPATH)/bin"
  fi
else
  INSTALL_BIN_DIR="${HOME}/.local/bin"
fi

mkdir -p "${INSTALL_BIN_DIR}"
BIN_PATH="${INSTALL_BIN_DIR}/selene"

# 1. Attempt prebuilt release binary download (GoReleaser)
if [ "${BUILD_FROM_SOURCE}" != "true" ]; then
  OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
  ARCH="$(uname -m)"
  case "${ARCH}" in
    x86_64|amd64) ARCH="x64" ;;
    arm64|aarch64) ARCH="arm64" ;;
    *) ARCH="" ;;
  esac

  if [ -z "${ARCH}" ] || [[ ! "${OS}" =~ ^(darwin|linux)$ ]]; then
    echo -e "${RED}❌ Error: Unsupported OS (${OS}) or Architecture (${ARCH}).${NC}" >&2
    echo -e "   Please build from source using: ${BOLD}curl -fsSL ... | bash -s -- --build${NC}" >&2
    exit 1
  fi

  echo -e "📦 ${BLUE}[Binary] Fetching prebuilt binary for ${OS}.${ARCH}...${NC}"

  if [ "${VERSION}" = "latest" ]; then
    RELEASE_URL="https://github.com/${REPO}/releases/latest/download/${OS}.${ARCH}.selene.tar.gz"
  else
    CLEAN_VER="${VERSION#v}"
    RELEASE_URL="https://github.com/${REPO}/releases/download/v${CLEAN_VER}/${OS}.${ARCH}.selene.tar.gz"
  fi

  TMP_DIR="$(mktemp -d)"
  trap 'rm -rf "${TMP_DIR}"' EXIT
  TAR_FILE="${TMP_DIR}/selene.tar.gz"

  if ! curl -fsSL -o "${TAR_FILE}" "${RELEASE_URL}" 2>/dev/null; then
    echo -e "${RED}❌ Error: Failed to download prebuilt release for ${OS}.${ARCH}.${NC}" >&2
    echo -e "   URL: ${RELEASE_URL}" >&2
    echo "" >&2
    echo -e "   To build from source instead, re-run with: ${BOLD}--build${NC}" >&2
    exit 1
  fi

  if ! tar -xzf "${TAR_FILE}" -C "${TMP_DIR}" 2>/dev/null; then
    echo -e "${RED}❌ Error: Failed to extract release archive.${NC}" >&2
    exit 1
  fi

  if [ -f "${TMP_DIR}/bin/selene" ]; then
    mv "${TMP_DIR}/bin/selene" "${BIN_PATH}"
  elif [ -f "${TMP_DIR}/selene" ]; then
    mv "${TMP_DIR}/selene" "${BIN_PATH}"
  else
    echo -e "${RED}❌ Error: Binary not found in extracted archive.${NC}" >&2
    exit 1
  fi

  chmod +x "${BIN_PATH}"
  echo -e "${GREEN}✓ Downloaded and installed prebuilt binary to ${BIN_PATH}${NC}"
  rm -rf "${TMP_DIR}"

else
  # 2. Build from source (Explicitly requested via --build)
  if ! command -v go &> /dev/null; then
    echo -e "${RED}Error: 'go' toolchain is required to build from source.${NC}" >&2
    exit 1
  fi
  echo -e "🔨 ${BLUE}[Source] Building and installing via 'go install'...${NC}"
  go install "github.com/${REPO}@${VERSION}"
  if [ -f "${BIN_PATH}" ]; then
    echo -e "${GREEN}✓ Installed via go install to ${BIN_PATH}${NC}"
  else
    echo -e "${RED}❌ Error: Binary not found at ${BIN_PATH} after go install.${NC}" >&2
    exit 1
  fi
fi

echo ""
echo -e "${GREEN}===============================================${NC}"
echo -e "${GREEN}✓ Selene is ready!${NC}"
echo -e "${GREEN}===============================================${NC}"
echo -e "Location: ${BOLD}${BIN_PATH}${NC}"

# Check PATH
if [[ ":$PATH:" != *":${INSTALL_BIN_DIR}:"* ]]; then
  echo ""
  echo -e "${YELLOW}⚠️  ${INSTALL_BIN_DIR} is not currently in your \$PATH.${NC}"
  echo -e "Add it to your shell configuration (.bashrc / .zshrc):"
  echo -e "  ${BOLD}export PATH=\"${INSTALL_BIN_DIR}:\$PATH\"${NC}"
fi

echo ""
"${BIN_PATH}" -version || true
