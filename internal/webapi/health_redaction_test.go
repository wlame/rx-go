package webapi

import (
	"testing"

	"github.com/wlame/rx-go/internal/hooks"
)

// A variable whose name marks it as a credential reads <redacted> in
// /health; any other is shown as set.
func TestEnvValueForHealth_RedactsCredentialNames(t *testing.T) {
	cases := map[string]string{
		"RX_X_KEY":              redactedEnvValue,
		"RX_AUTH":               redactedEnvValue,
		"RX_DSN":                redactedEnvValue,
		"RX_CLIENT_CREDENTIALS": redactedEnvValue,
		"RX_API_TOKEN":          redactedEnvValue,
		"RX_DB_SECRET":          redactedEnvValue,
		"RX_PASSWORD":           redactedEnvValue,
		"RX_LARGE_FILE_MB":      "5",
	}
	for name, want := range cases {
		if got := envValueForHealth(name, "5"); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// An http or https URL is shown without its user, query and fragment,
// where a secret is most often carried; any other value as it is.
func TestEnvValueForHealth_ShowsAURLWithoutUserQueryAndFragment(t *testing.T) {
	cases := []struct{ name, value, want string }{
		{"RX_HOOK_ON_COMPLETE_URL", "https://h.example.test/n?key=abc", "https://h.example.test/n"},
		{"RX_FRONTEND_URL", "http://u:pw@mirror.example.test/dist.tar.gz#part", "http://mirror.example.test/dist.tar.gz"},
		{"RX_HOOK_ON_FILE_URL", "https://h.example.test/plain", "https://h.example.test/plain"},
		{"RX_HOOK_ON_MATCH_URL", "http://127.0.0.1:9/n?", "http://127.0.0.1:9/n"},
		{"RX_FRONTEND_PATH", "/srv/viewer?x=1", "/srv/viewer?x=1"},
		{"RX_SOME_URL", "ftp://h.example.test/f?x=1", "ftp://h.example.test/f?x=1"},
		{"RX_EMPTY", "", ""},
		{"RX_TEXT", "not a url", "not a url"},
	}
	for _, tc := range cases {
		if got := envValueForHealth(tc.name, tc.value); got != tc.want {
			t.Errorf("%s=%q shows %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}

// The hooks object shows each URL as environment does.
func TestGetHookConfigMap_ShowsEachURLWithoutItsQuery(t *testing.T) {
	got := getHookConfigMap(hooks.HookEnv{
		OnCompleteURL: "https://h.example.test/n?key=abc",
		OnFileURL:     "https://u:pw@h.example.test/f#x",
	})
	want := map[string]string{
		"RX_HOOK_ON_COMPLETE_URL": "https://h.example.test/n",
		"RX_HOOK_ON_FILE_URL":     "https://h.example.test/f",
		"RX_HOOK_ON_MATCH_URL":    "",
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %v, want %q", key, got[key], value)
		}
	}
	if got["hooks_configured"] != true {
		t.Errorf("hooks_configured = %v, want true", got["hooks_configured"])
	}
}
