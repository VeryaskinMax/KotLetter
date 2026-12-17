# Source from /bin/sh with set -eu. Never sweep another build's files.
finish_test() { :; }

cleanup_build() {
  build_status=$?
  trap - EXIT
  trap '' INT HUP TERM
  finish_test || build_status=1
  rm -rf "${work:?}" || build_status=1
  exit "$build_status"
}

start_build() {
  # zsh scopes EXIT traps to the current function. Use the wrapper from a shell prompt.
  if [ -n "${ZSH_VERSION:-}" ]; then
    echo "Use /bin/sh or Packaging/with-build-work.sh" >&2
    return 1
  fi
  cd -P .
  for dir in "$PWD/.build" "$PWD/.build/work.noindex"; do
    if [ -L "$dir" ]; then
      echo "Refusing to build through a symlink: $dir" >&2
      exit 1
    fi
    mkdir -p "$dir"
  done
  work=$(mktemp -d "$PWD/.build/work.noindex/job.XXXXXXXX")
  readonly work
  trap cleanup_build EXIT
  trap 'exit 130' INT
  trap 'exit 143' TERM
  trap 'exit 129' HUP
  export GOCACHE="$work/go-cache"
  export GOTMPDIR="$work/go-tmp"
  export CLANG_MODULE_CACHE_PATH="$work/swift-cache"
  mkdir -p "$GOCACHE" "$GOTMPDIR" "$CLANG_MODULE_CACHE_PATH"
}
