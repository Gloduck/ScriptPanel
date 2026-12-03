# >>> ScriptPanel environment >>>
# {}
# relative PATH {"template":{"base":"$PATH","raw":"$SDK_ROOT/bin:$PATH","scope":"user"}}
__scriptpanel_user_PATH_path_state=$(
 set -- "${PATH-}" "${__scriptpanel_user_PATH_path_state-}" '' '' "${SDK_ROOT-}"'/bin'
 _sp_base=$1 _sp_state=$2 _sp_before=$3 _sp_after=$4
 shift 4
 _sp_unwrap() {
  [ -n "$_sp_state" ] || return 1
  _sp_sum=$(printf '%s' "$_sp_base" | command -p cksum) || return 1
  case $_sp_state in "$_sp_sum;"*) ;; *) return 1 ;; esac
  _sp_counts=${_sp_state#*;} _sp_n=${_sp_counts%;*}
  while [ -n "$_sp_n" ] && [ -n "$_sp_base" ]; do
   case $_sp_base in *:*) _sp_base=${_sp_base#*:} ;; *) _sp_base= ;; esac
   _sp_n=${_sp_n%?}
  done
  _sp_n=${_sp_counts#*;}
  while [ -n "$_sp_n" ] && [ -n "$_sp_base" ]; do
   case $_sp_base in *:*) _sp_base=${_sp_base%:*} ;; *) _sp_base= ;; esac
   _sp_n=${_sp_n%?}
  done
  return 0
 }
 if ! _sp_unwrap; then
  _sp_unwrap || :
 fi
 _sp_value= _sp_sep= _sp_count=
 _sp_add() { _sp_value=$_sp_value$_sp_sep$1; _sp_sep=:; _sp_count=.$_sp_count; }
 case $1 in ''|*:*) ;; *) _sp_add "$1" ;; esac
 shift
 _sp_front=$_sp_count
 if [ -n "$_sp_base" ]; then _sp_add "$_sp_base"; fi
 _sp_count=
 _sp_sum=$(printf '%s' "$_sp_value" | command -p cksum) && printf '%s;%s;%s' "$_sp_sum" "$_sp_front" "$_sp_count"
 printf '\n'
 printf '%s.' "$_sp_value"
)
PATH="${__scriptpanel_user_PATH_path_state#*'
'}"
__scriptpanel_user_PATH_path_state="${__scriptpanel_user_PATH_path_state%%'
'*}"
export __scriptpanel_user_PATH_path_state
export PATH="${PATH%.}"
# <<< ScriptPanel environment <<<
