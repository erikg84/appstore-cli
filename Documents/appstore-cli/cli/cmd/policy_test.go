package cmd

import (
	"strings"
	"testing"
)

func TestPolicyStatus(t *testing.T) {
	newFixture(t)
	useASC(t, map[string]string{
		"GET /v1/apps/6755406345/appStoreVersions":  `{"data":[{"id":"v1","attributes":{"platform":"IOS","versionString":"5.1.0","appStoreState":"REJECTED"}}]}`,
		"GET /v1/apps/6755406345/reviewSubmissions": `{"data":[]}`,
	})
	env, code := runJSON(t, "policy", "status", "cabinet-doors", "--store", "ios")
	if code != 5 || errCode(env) != "HUMAN_ACTION_REQUIRED" || !strings.Contains(mustJSON(env["result"]), "REJECTED") {
		t.Fatalf("rejected must need a human: %d %v", code, mustJSON(env))
	}
	useASC(t, map[string]string{
		"GET /v1/apps/6755406345/appStoreVersions":  `{"data":[{"id":"v1","attributes":{"platform":"IOS","versionString":"5.0.1","appStoreState":"READY_FOR_SALE"}}]}`,
		"GET /v1/apps/6755406345/reviewSubmissions": `{"data":[]}`,
	})
	env, code = runJSON(t, "policy", "status", "cabinet-doors", "--store", "ios")
	if code != 0 || resultOf(t, env)["stores"].([]any)[0].(map[string]any)["status"] != "clear" {
		t.Fatalf("clear: %d %v", code, mustJSON(env))
	}
	// Google has no API: always a human step with the console link
	t.Setenv("PLAY_DEVELOPER_ACCOUNT", "123456")
	env, code = runJSON(t, "policy", "status", "cabinet-doors", "--store", "android")
	if code != 5 || !strings.Contains(mustJSON(env), "play.google.com/console/developers/123456") || !strings.Contains(mustJSON(env), "Policy status") {
		t.Fatalf("google: %d %v", code, mustJSON(env))
	}
}
