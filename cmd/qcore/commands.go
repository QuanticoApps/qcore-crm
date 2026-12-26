package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/modules/version"
)

// commands are what whoever runs the server can do from its command line.
var commands = map[string]func(args []string){
	"create-account": createAccount,
	"reset-password": resetPassword,
	"keygen":         keygen,
	"update-wanted":  updateWanted,
	"update-report":  updateReport,
}

// parse reads -datadir and the arguments after it, or stops with the usage.
func parse(args []string, usage string, least, most int) (dataDir string, rest []string) {
	flags := flag.NewFlagSet("qcore", flag.ExitOnError)
	dir := flags.String("datadir", "./qcore-data", "directory for the databases")
	_ = flags.Parse(args)
	if flags.NArg() < least || flags.NArg() > most {
		log.Fatal("usage: qcore " + usage)
	}
	return *dir, flags.Args()
}

// createAccount asks the running server for an account, so that an address can
// be turned on only after its owner exists.
func createAccount(args []string) {
	_, rest := parse(args, "create-account email [organisation]", 1, 2)
	email, organisation := rest[0], "My CRM"
	if len(rest) == 2 {
		organisation = rest[1]
	}
	random := make([]byte, 12)
	_, _ = rand.Read(random)
	password := base64.RawURLEncoding.EncodeToString(random)
	body, _ := json.Marshal(map[string]string{"email": email, "password": password, "org_name": organisation})
	response, err := http.Post("http://127.0.0.1:8080/v1/auth/register", "application/json", bytes.NewReader(body))
	if err != nil {
		log.Fatal("the CRM is not running: ", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusCreated {
		answer, _ := io.ReadAll(response.Body)
		log.Fatal(strings.TrimSpace(string(answer)))
	}
	fmt.Printf("Account made.\nTemporary password: %s\nSign in with it, then change it under Account.\n", password)
}

func resetPassword(args []string) {
	dataDir, rest := parse(args, "reset-password [-datadir dir] email", 1, 1)
	password, keys, err := signin.Reset(context.Background(), dataDir, rest[0])
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Temporary password: %s\nSign in with it, then change it under Account.\n", password)
	if keys > 0 {
		fmt.Printf("%d key(s) still work. If someone else may have had your password, remove them under Account.\n", keys)
	}
}

func keygen(args []string) {
	dataDir, rest := parse(args, "keygen [-datadir dir] email [name]", 1, 2)
	name := "command line"
	if len(rest) == 2 {
		name = rest[1]
	}
	key, organisation, err := signin.Keygen(context.Background(), dataDir, rest[0], name)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Fprintf(os.Stdout, "Key (shown once): %s\nAI assistant address: <your CRM address>/v1/t/%s/mcp\n", key, organisation)
}

// updateWanted prints what the owner asked for under Account: "update", "look" or nothing.
// update.sh on the computer that runs the server reads it once a minute.
func updateWanted(args []string) {
	dataDir, _ := parse(args, "update-wanted [-datadir dir]", 0, 0)
	fmt.Println(version.Wanted(dataDir))
}

// updateReport records what update.sh found, read as name=value lines.
func updateReport(args []string) {
	dataDir, _ := parse(args, "update-report [-datadir dir]", 0, 0)
	if err := version.Report(dataDir, os.Stdin, time.Now()); err != nil {
		log.Fatal(err)
	}
}
