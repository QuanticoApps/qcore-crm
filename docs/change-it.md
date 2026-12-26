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
