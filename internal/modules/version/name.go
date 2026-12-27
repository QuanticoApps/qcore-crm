package version

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A version is told by its number and what it changed. The newer one's are not
// in this program, so they are read from its own versions.txt on GitHub. A
// commit that merges a change is named by GitHub and git, not by what it
// changed, so its title is never shown.

// publicFile is the list of versions as a newer version has it; {sha} is its change.
const publicFile = "https://raw.githubusercontent.com/QuanticoApps/qcore-crm/{sha}/internal/modules/version/versions.txt"

// title is what the newest version's own list says it changed.
var title = titleOf(versions)

func titleOf(list string) string {
	first, _, _ := strings.Cut(list, "\n")
	_, what, _ := strings.Cut(first, " ")
	return strings.TrimSpace(what)
}

// plainTitle is what the newest change that is not a merge says, as start.sh
// takes it. It is empty when the list holds none.
func plainTitle(list []listed) string {
	for _, version := range list {
		if len(version.Parents) < 2 {
			return firstLine(version.Commit.Message)
		}
	}
	return ""
}

// nameNewest is "Version N: what it changed" for the newest in the list. Without
// a number higher than this program's it is the plain title of the change. It is
// called by look, which holds looking.
func (r *railway) nameNewest(list []listed) string {
	sha := list[0].SHA
	if r.namedSHA == sha {
		return r.named
	}
	if r.fileURL != "" {
		line, err := firstLineAt(strings.ReplaceAll(r.fileURL, "{sha}", sha))
		if err != nil {
			log.Printf("could not read the number of the newer version: %v", err)
			return plainTitle(list)
		}
		first, what, _ := strings.Cut(line, " ")
		if n, err := strconv.Atoi(first); err == nil && n > number && strings.TrimSpace(what) != "" {
			r.namedSHA, r.named = sha, fmt.Sprintf("Version %d: %s", n, strings.TrimSpace(what))
			return r.named
		}
	}
	return plainTitle(list)
}

func firstLineAt(url string) (string, error) {
	request, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "qcore-crm")
	client := http.Client{Timeout: 10 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", response.Status)
	}
	line, err := bufio.NewReader(io.LimitReader(response.Body, 4096)).ReadString('\n')
	if err != nil && err != io.EOF {
		return "", err
	}
	return strings.TrimSpace(line), nil
}
