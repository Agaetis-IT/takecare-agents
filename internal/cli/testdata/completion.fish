# fish completion for takecare, written by "takecare completion fish".
# Load it with: takecare completion fish | source

# The words before the cursor: commandline -x since fish 4.0, -o before.
function __takecare_words
    commandline -xpc 2>/dev/null; or commandline -opc
end

function __takecare_needs_command
    test (count (__takecare_words)) -eq 1
end

# __takecare_is COMMAND [SUB]: the command (and its subcommand) typed.
function __takecare_is
    set -l w (__takecare_words)
    test (count $w) -gt (count $argv); or return 1
    for i in (seq (count $argv))
        set -l j (math $i + 1)
        test "$w[$j]" = "$argv[$i]"; or return 1
    end
end

# __takecare_first COMMAND: the word being completed is COMMAND's first.
function __takecare_first
    set -l w (__takecare_words)
    test (count $w) -eq 2; and test "$w[2]" = "$argv[1]"
end

complete -c takecare -f
complete -c takecare -n __takecare_needs_command -a init -d 'write the first files of an install, on a local branch'
complete -c takecare -n __takecare_needs_command -a status -d 'show what the install says about itself'
complete -c takecare -n __takecare_needs_command -a discover -d 'show an Intendant\'s newest survey'
complete -c takecare -n __takecare_needs_command -a review -d 'turn a survey\'s proposals into Map files, or review a Mécano\'s plan'
complete -c takecare -n __takecare_needs_command -a validate -d 'check the Map files, question files and the equipment list, offline'
complete -c takecare -n __takecare_needs_command -a verdict -d 'record your verdict on a run'
complete -c takecare -n __takecare_needs_command -a pause -d 'pause a role for at most 24h'
complete -c takecare -n __takecare_needs_command -a resume -d 'end a role\'s pause now'
complete -c takecare -n __takecare_needs_command -a training -d 'the demo on a k3d cluster of your own'
complete -c takecare -n __takecare_needs_command -a guide -d 'talk with a Guide through its Rope, with your own token'
complete -c takecare -n __takecare_needs_command -a config -d 'show the TAKECARE_ settings, values masked'
complete -c takecare -n __takecare_needs_command -a completion -d 'print a shell completion script'
complete -c takecare -n __takecare_needs_command -a version -d 'print the version, the commit and the Go version'

complete -c takecare -n '__takecare_is init' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is init' -l answers -r -F -d 'an answers file: run without asking'
complete -c takecare -n '__takecare_is init' -l branch -x -d 'the branch to commit on (default: takecare/init-<date>)'
complete -c takecare -n '__takecare_is init' -l dir -r -F -d 'the repository directory'
complete -c takecare -n '__takecare_is init' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is init' -l map-dir -r -F -d 'the Map directory, in the repository'
complete -c takecare -n '__takecare_is init' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is init' -l no-commit -d 'write the files, make no branch and no commit'
complete -c takecare -n '__takecare_is init' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is init' -l overwrite -d 'overwrite the files a person edited since the last run'
complete -c takecare -n '__takecare_is init' -l questions -r -F -d 'a directory of extra question files (repeatable)'
complete -c takecare -n '__takecare_is init' -l resources-dir -r -F -d 'the directory of the chart values and resources, in the repository'
complete -c takecare -n '__takecare_is init' -l state-dir -r -F -d 'the directory of the answers record, in the repository'

complete -c takecare -n '__takecare_is status' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is status' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is status' -l kubeconfig -r -F -d 'the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is status' -l namespace -x -d 'the operator\'s namespace'
complete -c takecare -n '__takecare_is status' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is status' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_is discover' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is discover' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is discover' -l intendant -x -d 'the Intendant (default: the only one in the namespace)'
complete -c takecare -n '__takecare_is discover' -l kubeconfig -r -F -d 'the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is discover' -l namespace -x -d 'the operator\'s namespace'
complete -c takecare -n '__takecare_is discover' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is discover' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_is review' -l accept -x -d 'the proposal ids to accept, comma-separated, or all'
complete -c takecare -n '__takecare_is review' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is review' -l all -d 'show the proposals already decided too'
complete -c takecare -n '__takecare_is review' -l branch -x -d 'the branch to commit on (default: takecare/review-<survey>)'
complete -c takecare -n '__takecare_is review' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is review' -l equipment-file -r -F -d 'the equipment list\'s file, for the equipment proposals'
complete -c takecare -n '__takecare_is review' -l intendant -x -d 'the Intendant (default: the only one in the namespace)'
complete -c takecare -n '__takecare_is review' -l item -x -d 'with --maintenance: your verdict on one step, <step id>=right|partly|wrong (repeatable)'
complete -c takecare -n '__takecare_is review' -l kubeconfig -r -F -d 'the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is review' -l maintenance -x -d 'show a Mécano\'s maintenance and its plan instead of a survey, and record your verdict on it'
complete -c takecare -n '__takecare_is review' -l map-dir -r -F -d 'the Map directory'
complete -c takecare -n '__takecare_is review' -l mark-validated -d 'mark every accepted Add and Update validated, today'
complete -c takecare -n '__takecare_is review' -l namespace -x -d 'the operator\'s namespace'
complete -c takecare -n '__takecare_is review' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is review' -l no-commit -d 'write the files, make no branch and no commit'
complete -c takecare -n '__takecare_is review' -l note -x -d 'with --maintenance: a note, at most 1,024 characters, never a credential'
complete -c takecare -n '__takecare_is review' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is review' -l skip -x -d 'the proposal ids to skip, comma-separated'
complete -c takecare -n '__takecare_is review' -l state-dir -r -F -d 'the directory of the review record'
complete -c takecare -n '__takecare_is review' -l survey -x -d 'the survey (default: the Intendant\'s newest Completed survey)'
complete -c takecare -n '__takecare_is review' -l verdict -x -a 'right partly wrong' -d 'with --maintenance: your verdict on the plan as a whole, right, partly or wrong'

complete -c takecare -n '__takecare_is validate' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is validate' -l equipment -r -F -d 'check this equipment list\'s file instead of the Map; the Map too with --map-dir'
complete -c takecare -n '__takecare_is validate' -l map-dir -r -F -d 'the Map directory'
complete -c takecare -n '__takecare_is validate' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is validate' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is validate' -l questions -r -F -d 'also check the question files of this directory, without running them'

complete -c takecare -n '__takecare_first verdict' -a 'investigation maintenance peakreview review'
complete -c takecare -n '__takecare_is verdict' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is verdict' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is verdict' -l item -x -d 'a verdict on one action of a review, step of a plan or change of a peak review: <id>=right|partly|wrong (repeatable)'
complete -c takecare -n '__takecare_is verdict' -l kubeconfig -r -F -d 'the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is verdict' -l namespace -x -d 'the operator\'s namespace'
complete -c takecare -n '__takecare_is verdict' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is verdict' -l note -x -d 'a note, at most 1,024 characters, never a credential'
complete -c takecare -n '__takecare_is verdict' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is verdict' -l value -x -a 'right partly wrong' -d 'right, partly or wrong (or as the argument after the name)'

complete -c takecare -n '__takecare_first pause' -a 'doc intendant kine mecano coach'
complete -c takecare -n '__takecare_is pause' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is pause' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is pause' -l for -x -d 'how long the pause lasts, at most 24h (for example 2h or 90m)'
complete -c takecare -n '__takecare_is pause' -l kubeconfig -r -F -d 'the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is pause' -l namespace -x -d 'the operator\'s namespace'
complete -c takecare -n '__takecare_is pause' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is pause' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is pause' -l yes -d 'replace a pause already set without asking'

complete -c takecare -n '__takecare_first resume' -a 'doc intendant kine mecano coach'
complete -c takecare -n '__takecare_is resume' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is resume' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is resume' -l kubeconfig -r -F -d 'the kubeconfig file (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is resume' -l namespace -x -d 'the operator\'s namespace'
complete -c takecare -n '__takecare_is resume' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is resume' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_first training' -a 'up incident follow verdict maintenance survey ranger pisteur reset down'

complete -c takecare -n '__takecare_is training up' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training up' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training up' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training up' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training up' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_is training incident' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training incident' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training incident' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training incident' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training incident' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is training incident' -l scenario -x -a 'proxy-timeout bad-config-rollout missing-secret-key' -d 'switch the demo to this scenario first: proxy-timeout, bad-config-rollout, missing-secret-key'

complete -c takecare -n '__takecare_is training follow' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training follow' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training follow' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training follow' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training follow' -l no-review -d 'stop at the publication, without the Kiné\'s review'
complete -c takecare -n '__takecare_is training follow' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_is training verdict' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training verdict' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training verdict' -l item -x -d 'with --review-value: your verdict on one action of the review, <id>=right|partly|wrong (repeatable)'
complete -c takecare -n '__takecare_is training verdict' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training verdict' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training verdict' -l note -x -d 'a note, at most 1,024 characters, never a credential'
complete -c takecare -n '__takecare_is training verdict' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is training verdict' -l review -d 'judge the review alone, without the diagnosis again'
complete -c takecare -n '__takecare_is training verdict' -l review-note -x -d 'a note on the review, at most 1,024 characters, never a credential'
complete -c takecare -n '__takecare_is training verdict' -l review-value -x -a 'right partly wrong' -d 'your verdict on the Kiné\'s review: right, partly or wrong (asked on a terminal without it)'
complete -c takecare -n '__takecare_is training verdict' -l value -x -a 'right partly wrong' -d 'your verdict on the diagnosis: right, partly or wrong (asked on a terminal without it)'

complete -c takecare -n '__takecare_is training maintenance' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training maintenance' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training maintenance' -l item -x -d 'with --value: your verdict on one step of the plan, <id>=right|partly|wrong (repeatable)'
complete -c takecare -n '__takecare_is training maintenance' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training maintenance' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training maintenance' -l note -x -d 'a note, at most 1,024 characters, never a credential'
complete -c takecare -n '__takecare_is training maintenance' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is training maintenance' -l value -x -a 'right partly wrong' -d 'your verdict on the plan: right, partly or wrong (asked on a terminal without it)'
complete -c takecare -n '__takecare_is training maintenance' -l yes -d 'start without asking: it spends your model key (required without a terminal)'

complete -c takecare -n '__takecare_is training survey' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training survey' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training survey' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training survey' -l new -d 'ask for a new survey first: it spends your model key'
complete -c takecare -n '__takecare_is training survey' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training survey' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is training survey' -l yes -d 'with --new: start without asking (required without a terminal)'

complete -c takecare -n '__takecare_is training ranger' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training ranger' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training ranger' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training ranger' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training ranger' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_is training pisteur' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training pisteur' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training pisteur' -l heal -d 'delete the planted flaw'
complete -c takecare -n '__takecare_is training pisteur' -l keep -d 'with --plant: leave the flaw planted'
complete -c takecare -n '__takecare_is training pisteur' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training pisteur' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training pisteur' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is training pisteur' -l plant -x -a 'MCP-01 MCP-03 SUP-01' -d 'plant a flaw for this check, and show what the next sweep finds: MCP-01, MCP-03, SUP-01'
complete -c takecare -n '__takecare_is training pisteur' -l yes -d 'with --plant: heal it without asking'

complete -c takecare -n '__takecare_is training reset' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training reset' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training reset' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training reset' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training reset' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_is training down' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is training down' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is training down' -l name -x -d 'the training cluster\'s name'
complete -c takecare -n '__takecare_is training down' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is training down' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is training down' -l yes -d 'delete without asking (required without a terminal)'

complete -c takecare -n '__takecare_is guide' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is guide' -l ask -x -d 'ask one question and print its answer; never prompts'
complete -c takecare -n '__takecare_is guide' -l ca-file -x -d 'a PEM bundle trusted besides the system\'s roots'
complete -c takecare -n '__takecare_is guide' -l context -x -d 'the kubeconfig context, for this run only'
complete -c takecare -n '__takecare_is guide' -l continue -x -d 'with --ask: the conversation to continue'
complete -c takecare -n '__takecare_is guide' -l kubeconfig -r -F -d 'the kubeconfig file, to read the Guide\'s address (default: KUBECONFIG, then ~/.kube/config)'
complete -c takecare -n '__takecare_is guide' -l namespace -x -d 'the Guide\'s namespace, to read its address'
complete -c takecare -n '__takecare_is guide' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is guide' -l output -x -a 'text json' -d 'output format: text or json'
complete -c takecare -n '__takecare_is guide' -l url -x -d 'the Rope\'s address (default: the Guide\'s status.rope.url)'

complete -c takecare -n '__takecare_first config' -a 'view'

complete -c takecare -n '__takecare_is config view' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is config view' -l env-file -r -F -d 'a settings file, read before the user\'s file (also TAKECARE_ENV_FILE)'
complete -c takecare -n '__takecare_is config view' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is config view' -l output -x -a 'text json' -d 'output format: text or json'

complete -c takecare -n '__takecare_first completion' -a 'zsh bash fish'

complete -c takecare -n '__takecare_is version' -l accessible -d 'line prompts instead of full screens'
complete -c takecare -n '__takecare_is version' -l no-color -d 'print no color'
complete -c takecare -n '__takecare_is version' -l output -x -a 'text json' -d 'output format: text or json'
