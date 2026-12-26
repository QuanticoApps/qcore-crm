package tenant

import "testing"

// A tenant named after a server database would open that file as its own.
func TestServerDatabaseNamesAreReserved(t *testing.T) {
	for _, id := range []string{"_master", "_platform"} {
		if validateTenantID(id) == nil {
			t.Errorf("%s accepted as a tenant id", id)
		}
	}
}
