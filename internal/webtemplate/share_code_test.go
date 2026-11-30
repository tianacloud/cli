package webtemplate

import (
	"net/http"
	"path/filepath"
	"testing"
)

func TestRestrictedTemplateSourceCarriesShareCode(t *testing.T) {
	called := false
	client, _ := fixtureShareClient(t, func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.URL.Path != "/api/v1/template-catalog/tpl-restricted/source" || r.URL.Query().Get("share_code") != "abcd-efgh" {
			t.Errorf("wrong source request: %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusForbidden)
	})
	client.ShareCode = "abcd-efgh"
	_, err := client.InitUnifiedTemplate(t.Context(), "tpl-restricted", "share", "", filepath.Join(t.TempDir(), "project"))
	if err == nil || !called {
		t.Fatal("source denial must reach caller", err, called)
	}
}
