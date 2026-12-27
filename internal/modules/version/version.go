// Package version tells the owner which change of the code this server was built from.
package version

import (
	"os"
	"time"

	"github.com/fastcrm/qcore/internal/platform"
)

// Info names the last change the server was built from. Every part is empty
// when the server was not built by start.sh, which is what passes them in.
// On Railway they are found another way: see railway.go.
type Info struct {
	ID    string `json:"id"`    // short id of the change
	Date  string `json:"date"`  // when it was made, as RFC 3339
	Title string `json:"title"` // its one-line description
}

// FromEnv reads what the build left in the environment.
func FromEnv() Info {
	return Info{ID: os.Getenv("QCORE_VERSION_ID"), Date: os.Getenv("QCORE_VERSION_DATE"), Title: os.Getenv("QCORE_VERSION_TITLE")}
}

// Module adds the calls behind the Update section of the Setup screen.
func Module(info Info, dataDir string) platform.Module {
	host := newRailway(info, dataDir, os.Getenv)
	return func(app *platform.App) {
		if host != nil {
			host.shared = app.Config.OpenSignup
			host.keyRoutes(app)
			go host.resume()
			go host.keepLooking()
		}
		app.Route("GET", "/v1/version", platform.SignedIn, func(*platform.Request) (any, error) {
			if host != nil {
				return host.current(), nil
			}
			return current(info, dataDir, time.Now()), nil
		})
		app.Route("POST", "/v1/update", platform.SignedIn, request(info, dataDir, host))
		app.Route("POST", "/v1/update/auto", platform.SignedIn, switchAuto(info, dataDir, host))
	}
}
