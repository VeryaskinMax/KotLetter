# Sourced by the build and verification scripts. Only a public fingerprint goes into the binaries.
config="$HOME/Library/Application Support/KotLetter/Signing"
identity=-

if [ -e "$config" ] || [ -L "$config" ]; then
  # Never silently change the designated requirement on a configured Mac.
  identity=$(cat "$config/identity.sha1") || {
    echo "Не удалось прочитать отпечаток сертификата KotLetter." >&2
    exit 1
  }
  case "$identity" in
    *[!0-9a-fA-F]*) identity= ;;
  esac
  if [ "${#identity}" -ne 40 ]; then
    echo "Неверный отпечаток сертификата в $config/identity.sha1" >&2
    exit 1
  fi
fi

write_vault_pin() {
  [ "$identity" != - ] || exit 1
  printf 'let vaultSigningLeaf = "%s"\n' "$identity" > "$1"
}
