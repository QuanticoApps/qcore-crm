// Package modules lists every module built into the server.
package modules

import (
	"github.com/fastcrm/qcore/internal/gsync"
	"github.com/fastcrm/qcore/internal/modules/assistant"
	"github.com/fastcrm/qcore/internal/modules/export"
	"github.com/fastcrm/qcore/internal/modules/objects"
	"github.com/fastcrm/qcore/internal/modules/recordops"
	"github.com/fastcrm/qcore/internal/modules/rules"
	"github.com/fastcrm/qcore/internal/modules/signin"
	"github.com/fastcrm/qcore/internal/platform"
)

// All returns the modules in the order their record hooks run: field checks,
// then the contact name, then validation rules on the finished record.
func All(google gsync.Config) []platform.Module {
	return []platform.Module{
		signin.Register,
		objects.Register,
		recordops.Register,
		rules.Register,
		gsync.Module(google),
		assistant.Register,
		export.Register,
	}
}
