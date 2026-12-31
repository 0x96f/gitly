# shellcheck shell=bash
# Chooses the admin's personal SSH public key. deploy.sh sources this file.
# It must work with the bash 3.2 that macOS ships.

ADMIN_KEY=""
ADMIN_KEY_TYPE=""
ADMIN_KEY_FINGERPRINT=""

admin_key_error() {
  echo "deploy.sh: $*" >&2
}

# Check that the text $1 is one SSH public key. On success, set ADMIN_KEY to
# "<type> <base64>" without the comment, plus the type and fingerprint.
# Print nothing, because the text could be a private key.
parse_public_key() {
  local LC_ALL=C
  local text="$1" info
  local type_re='ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com'
  local key_re="^(${type_re})[[:blank:]]+([A-Za-z0-9+/]+={0,2})([[:blank:]].*)?\$"

  # Drop surrounding whitespace, including the CR of a Windows line ending.
  text="${text#"${text%%[![:space:]]*}"}"
  text="${text%"${text##*[![:space:]]}"}"
  if [[ "$text" == *$'\n'* || "$text" == *$'\r'* || ! "$text" =~ $key_re ]]; then
    return 1
  fi
  ADMIN_KEY_TYPE="${BASH_REMATCH[1]}"
  ADMIN_KEY="${BASH_REMATCH[1]} ${BASH_REMATCH[3]}"
  info="$(printf '%s\n' "$ADMIN_KEY" | ssh-keygen -l -f - 2>/dev/null)" || return 1
  # The output is "<bits> <fingerprint> <comment> (<type>)".
  info="${info#* }"
  ADMIN_KEY_FINGERPRINT="${info%% *}"
}

# Print the start of a key file. Real public keys are much smaller than the limit.
read_key_file() {
  head -c 16384 "$1" 2>/dev/null | LC_ALL=C tr -d '\000'
}

# Use HCLOUD_SSH_PUBLIC_KEY, which is a raw public key or a path to one.
use_configured_admin_key() {
  local value="$1" path text
  local raw_re='^(ssh-|ecdsa-|sk-)[^[:space:]/]*[[:space:]]'

  if [[ "$value" == *"PRIVATE KEY"* ]]; then
    admin_key_error "HCLOUD_SSH_PUBLIC_KEY contains a private key. Set it to the public key (the .pub file) instead."
    return 1
  fi
  if [[ "$value" =~ $raw_re || "$value" == *$'\n'* ]]; then
    if ! parse_public_key "$value"; then
      admin_key_error "HCLOUD_SSH_PUBLIC_KEY is not a valid SSH public key."
      return 1
    fi
    echo "==> Using the admin SSH key from HCLOUD_SSH_PUBLIC_KEY (${ADMIN_KEY_FINGERPRINT})"
    return 0
  fi

  path="$value"
  # The tilde is literal here: the value was quoted, so bash did not expand it.
  # shellcheck disable=SC2088
  if [[ "$path" == "~/"* ]]; then
    path="${HOME:-}/${path#"~/"}"
  fi
  if [[ ! -f "$path" ]]; then
    admin_key_error "HCLOUD_SSH_PUBLIC_KEY file not found: ${path}"
    return 1
  fi
  if [[ ! -r "$path" ]]; then
    admin_key_error "cannot read the HCLOUD_SSH_PUBLIC_KEY file: ${path}"
    return 1
  fi
  text="$(read_key_file "$path")"
  if [[ "$text" == *"PRIVATE KEY"* ]]; then
    admin_key_error "HCLOUD_SSH_PUBLIC_KEY points to a private key: ${path}"
    admin_key_error "Use the public key instead. It usually has the same name and ends in .pub."
    return 1
  fi
  if ! parse_public_key "$text"; then
    admin_key_error "HCLOUD_SSH_PUBLIC_KEY file is not a valid SSH public key: ${path}"
    return 1
  fi
  echo "==> Using the admin SSH key ${path} (${ADMIN_KEY_FINGERPRINT})"
}

# Use a key from ~/.ssh. With several keys, the user must choose one.
find_admin_key() {
  local ssh_dir="${HOME:-}/.ssh"
  local file choice i count=0 picked=""
  local paths keys labels
  paths=()
  keys=()
  labels=()

  for file in "$ssh_dir"/*.pub; do
    if [[ -f "$file" && -r "$file" ]] && parse_public_key "$(read_key_file "$file")"; then
      paths[count]="$file"
      keys[count]="$ADMIN_KEY"
      labels[count]="${file}  ${ADMIN_KEY_TYPE}  ${ADMIN_KEY_FINGERPRINT}"
      count=$((count + 1))
    fi
  done

  if [[ "$count" -eq 0 ]]; then
    admin_key_error "no SSH public key found in ${ssh_dir}."
    echo "Create one with:  ssh-keygen -t ed25519" >&2
    echo "Or set HCLOUD_SSH_PUBLIC_KEY in infra/.env to the path of a public key in another place." >&2
    return 1
  fi

  if [[ "$count" -eq 1 ]]; then
    ADMIN_KEY="${keys[0]}"
    echo "==> Using the only SSH public key in ${ssh_dir}: ${labels[0]}"
    return 0
  fi

  if [[ ! -t 0 || ! -t 2 ]]; then
    admin_key_error "found several SSH public keys and cannot ask which one to use:"
    for ((i = 0; i < count; i++)); do
      echo "  ${labels[i]}" >&2
    done
    echo "Set HCLOUD_SSH_PUBLIC_KEY in infra/.env to one of these paths." >&2
    return 1
  fi

  echo "Found several SSH public keys. Which one should get admin access to the VM?" >&2
  for ((i = 0; i < count; i++)); do
    echo "  $((i + 1))) ${labels[i]}" >&2
  done
  while [[ -z "$picked" ]]; do
    if ! read -r -p "Enter a number from 1 to ${count}: " choice; then
      echo >&2
      admin_key_error "no SSH key chosen."
      return 1
    fi
    for ((i = 0; i < count; i++)); do
      if [[ "$choice" == "$((i + 1))" ]]; then
        picked="$i"
      fi
    done
    if [[ -z "$picked" ]]; then
      echo "That is not one of the choices." >&2
    fi
  done
  ADMIN_KEY="${keys[picked]}"
  echo "==> Using the admin SSH key ${labels[picked]}"
  echo "    To skip this question next time, add this line to infra/.env:"
  if [[ "${paths[picked]}" == *"'"* ]]; then
    printf '    HCLOUD_SSH_PUBLIC_KEY=%q\n' "${paths[picked]}"
  else
    printf "    HCLOUD_SSH_PUBLIC_KEY='%s'\n" "${paths[picked]}"
  fi
}

# Choose the key and export it as HCLOUD_SSH_PUBLIC_KEY for sst.config.ts.
select_admin_key() {
  if ! command -v ssh-keygen >/dev/null 2>&1; then
    admin_key_error "ssh-keygen is required but was not found in PATH"
    return 1
  fi
  if [[ -n "${HCLOUD_SSH_PUBLIC_KEY:-}" ]]; then
    use_configured_admin_key "$HCLOUD_SSH_PUBLIC_KEY" || return 1
  else
    find_admin_key || return 1
  fi
  export HCLOUD_SSH_PUBLIC_KEY="$ADMIN_KEY"
}
