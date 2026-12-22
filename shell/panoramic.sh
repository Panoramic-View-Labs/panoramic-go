# shell/panoramic.sh — Thin Zsh/Bash shim over the `panoramic` Go CLI.
# Never builds JSON in shell; delegates validation and sinks to `panoramic`.

panoramic_cli_bin() {
  if [[ -n "${PANORAMIC_BIN:-}" && -x "${PANORAMIC_BIN}" ]]; then
    printf '%s\n' "${PANORAMIC_BIN}"
    return 0
  fi
  command -v panoramic 2>/dev/null || return 1
}

panoramic_emit() {
  local bin
  bin="$(panoramic_cli_bin)" || {
    printf 'panoramic_emit: panoramic binary not found (set PANORAMIC_BIN or install panoramic)\n' >&2
    return 1
  }
  "$bin" emit "$@"
}

panoramic_gate_stamp() {
  local bin
  bin="$(panoramic_cli_bin)" || {
    printf 'panoramic_gate_stamp: panoramic binary not found (set PANORAMIC_BIN or install panoramic)\n' >&2
    return 1
  }
  "$bin" gates stamp "$@"
}

panoramic_export() {
  local bin
  bin="$(panoramic_cli_bin)" || return 1
  eval "$("$bin" env)"
}
