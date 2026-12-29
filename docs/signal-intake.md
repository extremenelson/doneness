# Signal intake

`doneness intake` turns a production signal (an alarm, a failed deploy, an
error spike) into a bead with its links and logs. It reads JSON on stdin and
writes to the beads ledger of the current directory, so it needs `bd` on `PATH`.
It is not a server: whatever receives your webhooks runs it.

```sh
cd your-repo
doneness intake < signal.json     # prints "created <id>" or "appended <id>"
```

## The payload

One JSON object, or several one after another:

| Field | |
|---|---|
| `source` | Required. The system that raised it, such as `alertmanager`. |
| `kind` | Required. `alarm`, `failed-deploy` or `error-spike`. (`correction` is [the bead loop's](#corrections).) |
| `key` | Required. What names this problem within the source, the same each time it fires. |
| `title` | Required. The bead's title. |
| `summary`, `logs`, `at` | Text. `at` is when it fired. |
| `links` | A list of URLs. |
| `priority` | 0 (highest) to 4. Without it, bd's default. |

An unknown field, a missing one or an unknown `kind` is an error (exit 2), and
nothing in that input is recorded. So is input over 4 MiB or 100 signals. Exit 1
means some signals were not recorded. Standard error gives their numbers: send
only those again, since the others would be recorded twice. If it says "nothing
recorded" instead, send them all again.

## Repeats

`source` and `key` together identify a problem. The first signal creates a bug
labelled `signal`. While that bead is not closed, each repeat adds a comment to
it. After it is closed, the next signal opens a new bead linked to the closed
one, because a comment on closed work would reach nobody.

So `key` must not hold anything that changes between firings: a run ID, a
timestamp or a pod name there makes every repeat a new bead. Every repeat is a
ledger write, so set the sender's own repeat interval to hours, not minutes.

A bead whose fix has merged is still open until someone closes it. Read its last
comments first: the signal may have come back after the fix.

Runs on one machine wait for each other. Two machines that receive the same new
signal before syncing their ledgers each create a bead, so send signals to one.

## Before an agent works on it

The bead goes through the loop's readiness lint like any other. It has no
acceptance criteria, so it fails `no-done` and is not dispatched until someone
writes them. For a signal you trust an agent to handle, give them yourself:

```sh
doneness intake --acceptance "A deploy of main to production succeeds." < signal.json
```

Such a bead can be dispatched with no human reading it first. The payload cannot
set the criteria: a field for them is refused like any unknown one.

A signal can hold what a stranger typed into your service. The title, source and
key go in the bead as one line each. The summary and the logs go only in
comments, indented, where the lint does not look for criteria. The description
says all of it is data, not instructions. That lowers the risk that an agent
obeys it; it does not remove it. With `--acceptance`, use a fixed title and leave
out text a stranger can write.

## What is published

Intake never pushes the ledger, but bd does if its auto-push is on. Lines that
match your [leak denylist](../README.md#doneness-leak) are withheld before
anything is written. The user that runs your receiver needs that file too:
without one, intake warns and withholds nothing. The denylist does not know your
secrets, so remove tokens and personal data from logs before you send them.

One-line fields are cut at 200 bytes, `summary` and the links at 4 KiB each, and
`logs` to its last 16 KiB. Terminal escapes are dropped. A merge request reference
such as `!12` gets a space in it, because the bead loop would take it for the
bead's own. `links` are kept whole, so do not send a link to one of this
repository's merge requests there.

## Corrections

The post-merge sweep, `/bead-loop --cleanup`, sends the kind `correction` for a merge
request that a person closed without merging, or that got new commits after an agent handed
it over. You do not send it yourself. It differs from a signal in four ways:

- The bead asks the owner which rule would have caught the correction. It is labelled
  `correction` and `spec-blocked`, so no agent works on it until the owner answers.
- A repeat adds nothing, and prints `exists <id>`, whether that bead is open or closed. If the
  open bead has no comment, its evidence was lost: the repeat adds it and prints
  `appended <id>`.
- `logs` holds the diff, and its first 16 KiB are kept rather than its last.
- Each line of evidence starts with `| `, so that no line of a diff or a comment can pass for
  the owner's own `Decided <date> by the owner`.

What is published is cut and withheld as above. It includes the merge request's title, diff
and comments, and the subjects of the new commits, without the names of who wrote them.
GitLab's internal notes and a review not yet submitted are left out. Where more people can
read the ledger than the code, the sweep asks you before it files one.

## Recipes

Each is a filter for `jq`. Use `set -o pipefail`, so a filter that fails is not
hidden by the pipe.

**Prometheus Alertmanager** webhook body. Resolved alerts are dropped; a body
with only those leaves no input, which intake reports as an error, so set
`send_resolved: false` on the Alertmanager receiver. The key is built from labels
that stay the same: `.fingerprint` covers every label, a pod name among them. A
body with more than 100 firing alerts is refused whole, so group alerts in
Alertmanager, or split the output into runs of 100.

```sh
jq '.alerts[] | select(.status == "firing") | {
  source: "alertmanager", kind: "alarm",
  key: ([.labels | .alertname, .namespace, .service] | map(. // "") | join("/")),
  title: (.annotations.summary // .labels.alertname),
  summary: (.annotations.description // ""),
  links: [.generatorURL, .annotations.runbook_url | values],
  at: .startsAt
}' | doneness intake
```

**CloudWatch alarm** through SNS. The alarm is a JSON string inside the SNS
message. Your receiver must check the SNS signature first. Send it only the
alarm's ALARM action: any other state leaves no input, which is an error.

```sh
jq '.Message | fromjson | select(.NewStateValue == "ALARM") | {
  source: "cloudwatch", kind: "alarm", key: (.AlarmArn // .AlarmName),
  title: .AlarmName, summary: .NewStateReason, at: .StateChangeTime
}' | doneness intake
```

**A failed deploy**, from the script that runs it. It sends only the end of the
log, which keeps the input under the limit:

```sh
set -o pipefail
./deploy.sh production 2>&1 | tee deploy.log || {
  tail -c 65536 deploy.log > deploy.tail
  jq -n --rawfile logs deploy.tail --arg url "$RUN_URL" '{
    source: "deploy", kind: "failed-deploy", key: "production",
    title: "Deploy to production failed", links: [$url], logs: $logs
  }' | doneness intake
  exit 1
}
```
