package main

import "testing"

func TestHostSettings(t *testing.T) {
	railway := map[string]string{"RAILWAY_PROJECT_ID": "p1", "PORT": "7000",
		"RAILWAY_PUBLIC_DOMAIN": "crm.up.railway.app", "RAILWAY_VOLUME_MOUNT_PATH": "/data"}
	without := func(name string) map[string]string {
		out := map[string]string{}
		for k, v := range railway {
			if k != name {
				out[k] = v
			}
		}
		return out
	}
	with := func(name, value string) map[string]string {
		out := without("")
		out[name] = value
		return out
	}
	tests := []struct {
		name string
		env  map[string]string
		want settings
	}{
		{"nothing set", nil, settings{"./qcore-data", ":8080", "", ""}},
		{"a port alone", map[string]string{"PORT": "9000"}, settings{"./qcore-data", ":9000", "", ""}},
		{"off Railway its names mean nothing", without("RAILWAY_PROJECT_ID"), settings{"./qcore-data", ":7000", "", ""}},
		{"Railway", railway, settings{"/data", ":7000", "https://crm.up.railway.app", "X-Real-IP"}},
		{"Railway with no volume", without("RAILWAY_VOLUME_MOUNT_PATH"), settings{"", ":7000", "https://crm.up.railway.app", "X-Real-IP"}},
		{"Railway before it has an address", without("RAILWAY_PUBLIC_DOMAIN"), settings{"/data", ":7000", "", "X-Real-IP"}},
		{"own domain wins", with("QCORE_PUBLIC_URL", "https://crm.example.com"), settings{"/data", ":7000", "https://crm.example.com", "X-Real-IP"}},
	}
	for _, test := range tests {
		if got := hostSettings(func(name string) string { return test.env[name] }); got != test.want {
			t.Errorf("%s: got %+v, want %+v", test.name, got, test.want)
		}
	}
}
