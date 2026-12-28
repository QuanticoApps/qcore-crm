package version

import "strings"

// A version is told by its number and what it changed. The newer one's are not
// in this program, so they are read from its own versions.txt on GitHub. A
// commit that merges a change is named by GitHub and git, not by what it
// changed, so its title is never shown.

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
