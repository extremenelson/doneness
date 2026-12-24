---
description: Run this repository's done-gate with the doneness binary, and stop with install steps if it is not on PATH.
---

Run `command -v doneness` on its own.

If it prints nothing, stop. Do not install it, and do not run the repository's
check some other way and call that a pass. Tell the user that the plugin does not
include the binary, and that this installs it:

```sh
go install github.com/extremenelson/doneness@latest
```

`go install` writes to `$(go env GOBIN)`, or to `$(go env GOPATH)/bin` when that is
empty, and that directory must be on `PATH`.

If it prints a path, run `doneness check` and wait for it to exit. It can wait for a
free slot and then run the whole suite, so give it a long timeout or run it in the
background, and do not edit the tree while it runs. Report its result by exit status:

- 0: the gate passed.
- 1: with a `doneness: FAILED:` line, the check failed; show the failure. Without that
  line, doneness could not run the check; show its error, and do not call it a failure
  of the code.
- 2: a configuration error, such as no `.doneness.json`. `doneness adopt` shows how to
  set the repository up, and writes nothing without `--apply`.
- 3: the tree changed while the check ran. Either the check wrote files, and a gate must
  only verify, or something else edited them. Show the paths it lists.
- 4: the check timed out.
- 130: the check was interrupted.
- Any other status, or none: the check did not finish, so nothing is proven.
