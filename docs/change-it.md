# Change the code

The licence lets you change the CRM for your own business. The server is in Go under `cmd/` and `internal/`, and the screens are one file, `web/app.html`.

After a change, run `./start.sh` to build and start your version.

`./update.sh` refuses to run while files in the folder have been edited, so an edited copy does not take our updates by itself.

## Run the tests

You need Go, and `curl` and `python3` for the second line.

```sh
go test ./...
scripts/verify.sh
```

## Raise the version number

People tell us the number at the top of **Account** when they ask for help, so it must name one version only. Every change to the program raises it by one.

Add a line at the top of `internal/modules/version/versions.txt`: the next number, a space, and what changed in a few words. The number is built into the program, so it is right on every kind of install.

`scripts/verify.sh` first runs `scripts/check-version.sh`, which fails when the program differs from the main line and the number is not higher. Run `git fetch origin main` before it, so that it compares with the newest. When someone else's change took your number first, the two lines clash as you bring theirs in: keep both, and give yours the next number.

Guides, tests, `scripts/`, `relay/` and `collector/` need no new number: none of them is in the CRM that runs.

Changing only your own copy? Leave the number as it is, so that it says which version you started from, and run `OWN_COPY=1 scripts/verify.sh`.
