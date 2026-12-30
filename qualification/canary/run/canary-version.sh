# POSIX sh. Sourced by the kit and copied into the standalone network check.
# cc_version_ok EXPECTED COMMAND [ARG...] leaves the command status in _vrc
# and its printable output in _vout for diagnostics.
# Append the status before the pipe so command substitution preserves every
# newline. Replace nonprinting bytes (especially NUL) with a disallowed
# character before the shell captures the combined output.
cc_version_ok() {
  _record=$(
    {
      shift
      _status=0
      "$@" 2>&1 || _status=$?
      printf ':%s' "$_status"
    } | LC_ALL=C tr -c '[:print:]\n' '?'
  ) || { _vrc=unknown; _vout='cannot read version output'; return 1; }
  _vrc=${_record##*:}
  _vout=${_record%:*}
  # Strip at most one final LF.
  _lf='
'
  _vout=${_vout%"$_lf"}
  case $1 in '' | *'?'* | *"$_lf"*) return 1 ;; esac
  [ "$_vrc" = 0 ] || return 1
  [ "$_vout" = "$1" ] || [ "$_vout" = "$1 (Claude Code)" ]
}
