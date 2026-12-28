#compdef takecare
# zsh completion for takecare, written by "takecare completion zsh".
# Install it as _takecare in a directory of $fpath, before compinit runs.

_takecare() {
  local curcontext="$curcontext" state line
  typeset -A opt_args
  _arguments -C '1:command:->command' '*::argument:->argument'
  case $state in
    command)
      local -a commands
      commands=(
        'init:write the first files of an install, on a local branch'
        'status:show what the install says about itself'
        'discover:show an Intendant'\''s newest survey'
        'review:turn a survey'\''s proposals into Map files, or review a Mécano'\''s plan'
        'validate:check the Map files, question files and the equipment list, offline'
        'verdict:record your verdict on a run'
        'pause:pause a role for at most 24h'
        'resume:end a role'\''s pause now'
        'training:the demo on a k3d cluster of your own'
        'guide:talk with a Guide through its Rope, with your own token'
        'config:show the TAKECARE_ settings, values masked'
        'completion:print a shell completion script'
        'version:print the version, the commit and the Go version'
      )
      _describe -t commands 'takecare command' commands
      ;;
    argument)
      case $line[1] in
        (init)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--answers=[an answers file\: run without asking]:answers:_files' \
            '--branch=[the branch to commit on (default\: takecare/init-<date>)]:branch: ' \
            '--dir=[the repository directory]:dir:_files' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--map-dir=[the Map directory, in the repository]:map-dir:_files' \
            '--no-color[print no color]' \
            '--no-commit[write the files, make no branch and no commit]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--overwrite[overwrite the files a person edited since the last run]' \
            '--questions=[a directory of extra question files (repeatable)]:questions:_files' \
            '--resources-dir=[the directory of the chart values and resources, in the repository]:resources-dir:_files' \
            '--state-dir=[the directory of the answers record, in the repository]:state-dir:_files'
          ;;
        (status)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--kubeconfig=[the kubeconfig file (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--namespace=[the operator'\''s namespace]:namespace: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
        (discover)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--intendant=[the Intendant (default\: the only one in the namespace)]:intendant: ' \
            '--kubeconfig=[the kubeconfig file (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--namespace=[the operator'\''s namespace]:namespace: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
        (review)
          _arguments \
            '--accept=[the proposal ids to accept, comma-separated, or all]:accept: ' \
            '--accessible[line prompts instead of full screens]' \
            '--all[show the proposals already decided too]' \
            '--branch=[the branch to commit on (default\: takecare/review-<survey>)]:branch: ' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--equipment-file=[the equipment list'\''s file, for the equipment proposals]:equipment-file:_files' \
            '--intendant=[the Intendant (default\: the only one in the namespace)]:intendant: ' \
            '--item=[with --maintenance\: your verdict on one step, <step id>=right|partly|wrong (repeatable)]:item: ' \
            '--kubeconfig=[the kubeconfig file (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--maintenance=[show a Mécano'\''s maintenance and its plan instead of a survey, and record your verdict on it]:maintenance: ' \
            '--map-dir=[the Map directory]:map-dir:_files' \
            '--mark-validated[mark every accepted Add and Update validated, today]' \
            '--namespace=[the operator'\''s namespace]:namespace: ' \
            '--no-color[print no color]' \
            '--no-commit[write the files, make no branch and no commit]' \
            '--note=[with --maintenance\: a note, at most 1,024 characters, never a credential]:note: ' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--skip=[the proposal ids to skip, comma-separated]:skip: ' \
            '--state-dir=[the directory of the review record]:state-dir:_files' \
            '--survey=[the survey (default\: the Intendant'\''s newest Completed survey)]:survey: ' \
            '--verdict=[with --maintenance\: your verdict on the plan as a whole, right, partly or wrong]:verdict:(right partly wrong)'
          ;;
        (validate)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--equipment=[check this equipment list'\''s file instead of the Map; the Map too with --map-dir]:equipment:_files' \
            '--map-dir=[the Map directory]:map-dir:_files' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--questions=[also check the question files of this directory, without running them]:questions:_files'
          ;;
        (verdict)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--item=[a verdict on one action of a review, step of a plan or change of a peak review\: <id>=right|partly|wrong (repeatable)]:item: ' \
            '--kubeconfig=[the kubeconfig file (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--namespace=[the operator'\''s namespace]:namespace: ' \
            '--no-color[print no color]' \
            '--note=[a note, at most 1,024 characters, never a credential]:note: ' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--value=[right, partly or wrong (or as the argument after the name)]:value:(right partly wrong)' \
            '1:argument:(investigation maintenance peakreview review)'
          ;;
        (pause)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--for=[how long the pause lasts, at most 24h (for example 2h or 90m)]:for: ' \
            '--kubeconfig=[the kubeconfig file (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--namespace=[the operator'\''s namespace]:namespace: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--yes[replace a pause already set without asking]' \
            '1:argument:(doc intendant kine mecano coach)'
          ;;
        (resume)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--kubeconfig=[the kubeconfig file (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--namespace=[the operator'\''s namespace]:namespace: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '1:argument:(doc intendant kine mecano coach)'
          ;;
        (training)
          _takecare_training
          ;;
        (guide)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--ask=[ask one question and print its answer; never prompts]:ask: ' \
            '--ca-file=[a PEM bundle trusted besides the system'\''s roots]:ca-file: ' \
            '--context=[the kubeconfig context, for this run only]:context: ' \
            '--continue=[with --ask\: the conversation to continue]:continue: ' \
            '--kubeconfig=[the kubeconfig file, to read the Guide'\''s address (default\: KUBECONFIG, then ~/.kube/config)]:kubeconfig:_files' \
            '--namespace=[the Guide'\''s namespace, to read its address]:namespace: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--url=[the Rope'\''s address (default\: the Guide'\''s status.rope.url)]:url: '
          ;;
        (config)
          _takecare_config
          ;;
        (completion)
          _arguments \
            '1:argument:(zsh bash fish)'
          ;;
        (version)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
      esac
      ;;
  esac
}

_takecare_training() {
  local curcontext="$curcontext" state line
  typeset -A opt_args
  _arguments -C '1:command:(up incident follow verdict maintenance survey ranger pisteur reset down)' '*::argument:->argument'
  case $state in
    argument)
      case $line[1] in
        (up)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
        (incident)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--scenario=[switch the demo to this scenario first\: proxy-timeout, bad-config-rollout, missing-secret-key]:scenario:(proxy-timeout bad-config-rollout missing-secret-key)'
          ;;
        (follow)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--no-review[stop at the publication, without the Kiné'\''s review]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
        (verdict)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--item=[with --review-value\: your verdict on one action of the review, <id>=right|partly|wrong (repeatable)]:item: ' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--note=[a note, at most 1,024 characters, never a credential]:note: ' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--review[judge the review alone, without the diagnosis again]' \
            '--review-note=[a note on the review, at most 1,024 characters, never a credential]:review-note: ' \
            '--review-value=[your verdict on the Kiné'\''s review\: right, partly or wrong (asked on a terminal without it)]:review-value:(right partly wrong)' \
            '--value=[your verdict on the diagnosis\: right, partly or wrong (asked on a terminal without it)]:value:(right partly wrong)'
          ;;
        (maintenance)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--item=[with --value\: your verdict on one step of the plan, <id>=right|partly|wrong (repeatable)]:item: ' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--note=[a note, at most 1,024 characters, never a credential]:note: ' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--value=[your verdict on the plan\: right, partly or wrong (asked on a terminal without it)]:value:(right partly wrong)' \
            '--yes[start without asking\: it spends your model key (required without a terminal)]'
          ;;
        (survey)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--new[ask for a new survey first\: it spends your model key]' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--yes[with --new\: start without asking (required without a terminal)]'
          ;;
        (ranger)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
        (pisteur)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--heal[delete the planted flaw]' \
            '--keep[with --plant\: leave the flaw planted]' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--plant=[plant a flaw for this check, and show what the next sweep finds\: MCP-01, MCP-03, SUP-01]:plant:(MCP-01 MCP-03 SUP-01)' \
            '--yes[with --plant\: heal it without asking]'
          ;;
        (reset)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
        (down)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--name=[the training cluster'\''s name]:name: ' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)' \
            '--yes[delete without asking (required without a terminal)]'
          ;;
      esac
      ;;
  esac
}

_takecare_config() {
  local curcontext="$curcontext" state line
  typeset -A opt_args
  _arguments -C '1:command:(view)' '*::argument:->argument'
  case $state in
    argument)
      case $line[1] in
        (view)
          _arguments \
            '--accessible[line prompts instead of full screens]' \
            '--env-file=[a settings file, read before the user'\''s file (also TAKECARE_ENV_FILE)]:env-file:_files' \
            '--no-color[print no color]' \
            '--output=[output format\: text or json]:output:(text json)'
          ;;
      esac
      ;;
  esac
}

if [ "$funcstack[1]" = "_takecare" ]; then
  _takecare "$@"
else
  compdef _takecare takecare
fi
