// SPDX-License-Identifier: GPL-3.0-only
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Send the production client's requests only to a private TLS test listener.
func TestTLSRequests(t *testing.T) {
	setup(t)
	var sent, redirected, created atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		if r.Header.Get("Authorization") != fakeToken || r.Header.Get("Content-Type") != "application/json" {
			t.Error("incorrect headers")
		}
		data, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case pro + "status":
			if r.Method != "GET" || r.URL.RawQuery != "" || string(data) != `{"instance_uuid":"pro-7"}` {
				t.Error("GET request did not carry the documented JSON body")
			}
			io.WriteString(w, `{"code":"Success","data":"running"}`)
		case pro + "power_on":
			http.Redirect(w, r, "/must-not-follow", http.StatusTemporaryRedirect)
		case pro + "create":
			created.Add(1)
			c, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			c.Close()
		case pro + "list":
			w.WriteHeader(403)
			fmt.Fprintf(w, "rejected token %s", fakeToken)
		default:
			redirected.Add(1)
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	target, _ := url.Parse(srv.URL)
	client := srv.Client()
	roundtrip := stub(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host != "api.autodl.com" || req.URL.Scheme != "https" {
			t.Fatal("unexpected endpoint")
		}
		local := req.Clone(req.Context())
		local.URL.Host = target.Host
		local.Host = target.Host
		return client.Transport.RoundTrip(local)
	})
	for _, c := range []struct {
		args   []string
		code   int
		expect string
	}{
		{[]string{"status", "pro-7"}, 0, "running"},
		{[]string{"start", "pro-7", "--yes"}, 1, "重定向"},
		{[]string{"new", "--gpu", "5090", "--image", "image-a", "--cuda", "118", "--yes"}, 1, "重复操作"},
		{[]string{"list"}, 1, "鉴权"},
	} {
		var b bytes.Buffer
		rc := run(context.Background(), c.args, strings.NewReader(""), &b, &b, roundtrip)
		if rc != c.code || !strings.Contains(b.String(), c.expect) || strings.Contains(b.String(), fakeToken) {
			t.Fatalf("%v code %d unexpected response", c.args, rc)
		}
	}
	if redirected.Load() != 0 || created.Load() != 1 || sent.Load() != 4 {
		t.Fatal("redirect or duplicate request")
	}
}

func TestOfflineConfirmationAndInput(t *testing.T) {
	setup(t)
	for _, args := range [][]string{
		{"new", "--gpu", "5090", "--image", "image-a", "--cuda", "12.1"},
		{"new", "--gpu", "5090", "--image", "image-a", "--cuda", "invalid", "--yes"},
		{"release", "pro-lab", "--confirm", "pro-other"},
		{"stop", "训练机"}, {"save-image", "pro-lab", "--name", "lab"},
		{"wait", "pro-a", "--for", "unknown"}, {"list", "--page-size", "0"},
		{"download", "pro-abc", "/tmp/a;test", "out"}, {"exec", "pro-lab", "--json", "--", "echo"},
	} {
		invoke(t, "", 2, nil, args...)
	}
	msg := invoke(t, "", 0, nil, "start", "pro-abc", "--start-command", "a-private-command", "--dry-run", "--json")
	if strings.Contains(msg, "a-private-command") {
		t.Fatal("command exposed by preview")
	}
}

func TestFallbackAndWait(t *testing.T) {
	setup(t)
	invoke(t, "", 0, []step{
		{"GET", pro + "status", "*", `!{"code":"RequestParameterIsWrong"}`},
		{"GET", pro + "status?instance_uuid=pro-1", "", "\"shutdown\""},
	}, "wait", "pro-1", "--for", "stopped")
	invoke(t, "", 1, []step{{"GET", pro + "status", "*", "\"starting\""}}, "wait", "pro-1", "--wait-timeout", "25ms")
	invoke(t, "", 1, []step{{"POST", pro + "list", "*", "!<bad>"}}, "list")
	invoke(t, "", 1, []step{{"POST", pro + "list", "*", "{\"page_index\":2,\"list\":[]}"}}, "list")
}

func TestAuthStateAndImport(t *testing.T) {
	setup(t)
	home := os.Getenv("AUTODL_HOME")
	cfg := filepath.Join(home, "旧配置.json")
	t.Setenv("AUTODL_TOKEN", "")
	os.WriteFile(cfg, []byte("\ufeff"+`{"token":"`+fakeToken+`","base_url":"https://example.invalid","quick_create":{"sample":true}}`), 0600)
	ok := []step{{"POST", pro + "list", "*", "{\"list\":[]}"}}
	invoke(t, "", 0, ok, "account", "add", "lab@example.org", "--from-config", cfg)
	invoke(t, "", 0, ok, "login", "--from-config", cfg)
	invoke(t, "", 0, nil, "account", "alias", "lab@example.org", "work")
	invoke(t, "", 2, nil, "account", "alias", "work", "WORK")
	if e := update(func(d *index) error {
		d.Items = append(d.Items, account{Name: "school", Secret: "fake-token-2"})
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	invoke(t, "", 0, nil, "account", "switch", "school")
	t.Setenv("AUTODL_TOKEN", "fake-env-token")
	invoke(t, "", 0, []step{{"GET", pro + "status", "*", "\"running\""}}, "--account", "WORK", "status", "pro-a")
	if res := invoke(t, "", 0, nil, "account", "current"); strings.TrimSpace(res) != "AUTODL_TOKEN" {
		t.Fatal("environment precedence")
	}
	t.Setenv("AUTODL_TOKEN", "")
	if res := invoke(t, "", 0, nil, "account", "current"); strings.TrimSpace(res) != "school" {
		t.Fatal("override changed persistent selection")
	}
	before, _ := os.ReadFile(filepath.Join(home, "accounts.dat"))
	invoke(t, fakeToken, 1, []step{{"POST", pro + "list", "*", "!{\"code\":\"denied\"}"}}, "login", "school", "--replace", "--token-stdin")
	after, _ := os.ReadFile(filepath.Join(home, "accounts.dat"))
	if !bytes.Equal(before, after) {
		t.Fatal("failed login changed local state")
	}
	if err := os.WriteFile(filepath.Join(home, "accounts.dat"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	invoke(t, "", 1, nil, "account", "current")
}

func TestDomainAndSnapshot(t *testing.T) {
	setup(t)
	for _, v := range []string{"example.com", "host.autodl.com.evil.invalid", "x.autodl.com?x", "x.autodl.com:7/", "site@a.autodl.com", "-o.autodl.com", "a.autodl.com:65536"} {
		if cleanDomain(v) != "" {
			t.Fatalf("accepted %q", v)
		}
	}
	out := invoke(t, "", 0, []step{{"GET", pro + "snapshot", "*", `{"region_sign":"bj","usage_info":{"valid":true,"cpu_usage_percent":5.5}}`}}, "show", "pro-abc", "--json")
	if !strings.Contains(out, "pro-abc") {
		t.Fatal("instance id missing in JSON")
	}
	if shellArg("a'b") != "'a'\"'\"'b'" {
		t.Fatal("ssh argument quoting")
	}
}
func TestPackagedCLI(t *testing.T) {
	path := os.Getenv("AUTODL_TEST_EXE")
	if path == "" {
		t.Skip("set AUTODL_TEST_EXE to check the separately built executable")
	}
	setup(t)
	t.Setenv("AUTODL_TOKEN", "")
	if e := update(func(d *index) error {
		d.Active = "default"
		d.Items = []account{{Name: "default", Secret: "fake-token-0"}, {Name: "lab@example.org", Secret: fakeToken}}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	check := func(expect string, args ...string) {
		cmd := exec.Command(path, args...)
		cmd.Dir = t.TempDir()
		b, e := cmd.CombinedOutput()
		if e != nil || !bytes.Contains(b, []byte(expect)) || bytes.Contains(b, []byte(fakeToken)) {
			t.Fatalf("packaged CLI %v: %v", args, e)
		}
		if args[len(args)-1] == "--json" && !json.Valid(b) {
			t.Fatal("invalid packaged JSON")
		}
	}
	check("autodl "+version, "version")
	check("work", "account", "alias", "lab@example.org", "work")
	check("lab@example.org", "account", "switch", "work")
	check("lab@example.org", "account", "current")
	check("default", "--account", "default", "account", "current")
	check("lab@example.org", "account", "current")
	check("5090-p", "new", "--gpu", "5090", "--image", "image-demo", "--name", "中文 标签", "--cuda", "12.1", "--dry-run", "--json")
	check("base-image-", "images", "--public", "--json")
	check("lab@example.org", "logout", "work", "--yes")
}
