# bash completion for takecare, written by "takecare completion bash".
# Load it with: source <(takecare completion bash)

_takecare() {
  local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
  local key flags='' valued='' words=''
  COMPREPLY=()
  if [[ $COMP_CWORD -eq 1 ]]; then
    COMPREPLY=($(compgen -W 'init status discover review validate verdict pause resume training guide config completion version' -- "$cur"))
    return 0
  fi
  key=${COMP_WORDS[1]}
  case $key in
    training|config) [[ $COMP_CWORD -ge 3 ]] && key="$key ${COMP_WORDS[2]}" ;;
  esac
  case $key in
    'init') flags='--accessible --answers --branch --dir --env-file --map-dir --no-color --no-commit --output --overwrite --questions --resources-dir --state-dir'; valued='--answers --branch --dir --env-file --map-dir --output --questions --resources-dir --state-dir'; ;;
    'status') flags='--accessible --context --kubeconfig --namespace --no-color --output'; valued='--context --kubeconfig --namespace --output'; ;;
    'discover') flags='--accessible --context --intendant --kubeconfig --namespace --no-color --output'; valued='--context --intendant --kubeconfig --namespace --output'; ;;
    'review') flags='--accept --accessible --all --branch --context --equipment-file --intendant --item --kubeconfig --maintenance --map-dir --mark-validated --namespace --no-color --no-commit --note --output --skip --state-dir --survey --verdict'; valued='--accept --branch --context --equipment-file --intendant --item --kubeconfig --maintenance --map-dir --namespace --note --output --skip --state-dir --survey --verdict'; ;;
    'validate') flags='--accessible --equipment --map-dir --no-color --output --questions'; valued='--equipment --map-dir --output --questions'; ;;
    'verdict') flags='--accessible --context --item --kubeconfig --namespace --no-color --note --output --value'; valued='--context --item --kubeconfig --namespace --note --output --value'; words='investigation maintenance peakreview review'; ;;
    'pause') flags='--accessible --context --for --kubeconfig --namespace --no-color --output --yes'; valued='--context --for --kubeconfig --namespace --output'; words='doc intendant kine mecano coach'; ;;
    'resume') flags='--accessible --context --kubeconfig --namespace --no-color --output'; valued='--context --kubeconfig --namespace --output'; words='doc intendant kine mecano coach'; ;;
    'training') words='up incident follow verdict maintenance survey ranger pisteur reset down'; ;;
    'training up') flags='--accessible --env-file --name --no-color --output'; valued='--env-file --name --output'; ;;
    'training incident') flags='--accessible --env-file --name --no-color --output --scenario'; valued='--env-file --name --output --scenario'; ;;
    'training follow') flags='--accessible --env-file --name --no-color --no-review --output'; valued='--env-file --name --output'; ;;
    'training verdict') flags='--accessible --env-file --item --name --no-color --note --output --review --review-note --review-value --value'; valued='--env-file --item --name --note --output --review-note --review-value --value'; ;;
    'training maintenance') flags='--accessible --env-file --item --name --no-color --note --output --value --yes'; valued='--env-file --item --name --note --output --value'; ;;
    'training survey') flags='--accessible --env-file --name --new --no-color --output --yes'; valued='--env-file --name --output'; ;;
    'training ranger') flags='--accessible --env-file --name --no-color --output'; valued='--env-file --name --output'; ;;
    'training pisteur') flags='--accessible --env-file --heal --keep --name --no-color --output --plant --yes'; valued='--env-file --name --output --plant'; ;;
    'training reset') flags='--accessible --env-file --name --no-color --output'; valued='--env-file --name --output'; ;;
    'training down') flags='--accessible --env-file --name --no-color --output --yes'; valued='--env-file --name --output'; ;;
    'guide') flags='--accessible --ask --ca-file --context --continue --kubeconfig --namespace --no-color --output --url'; valued='--ask --ca-file --context --continue --kubeconfig --namespace --output --url'; ;;
    'config') words='view'; ;;
    'config view') flags='--accessible --env-file --no-color --output'; valued='--env-file --output'; ;;
    'completion') words='zsh bash fish'; ;;
    'version') flags='--accessible --no-color --output'; valued='--output'; ;;
  esac
  if [[ " $valued " == *" $prev "* ]]; then
    case $prev in
      --output) COMPREPLY=($(compgen -W 'text json' -- "$cur")) ;;
      --plant) COMPREPLY=($(compgen -W 'MCP-01 MCP-03 SUP-01' -- "$cur")) ;;
      --review-value) COMPREPLY=($(compgen -W 'right partly wrong' -- "$cur")) ;;
      --scenario) COMPREPLY=($(compgen -W 'proxy-timeout bad-config-rollout missing-secret-key' -- "$cur")) ;;
      --value) COMPREPLY=($(compgen -W 'right partly wrong' -- "$cur")) ;;
      --verdict) COMPREPLY=($(compgen -W 'right partly wrong' -- "$cur")) ;;
    esac
    return 0
  fi
  if [[ $cur == -* ]]; then
    COMPREPLY=($(compgen -W "$flags" -- "$cur"))
  elif [[ $COMP_CWORD -eq 2 && -n $words ]]; then
    COMPREPLY=($(compgen -W "$words" -- "$cur"))
  fi
  return 0
}

complete -o default -F _takecare takecare
