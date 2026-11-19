package config_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	_ "github.com/metacubex/mihomo/hub/executor"
)

func TestParseUgreenConnectTextRuleProviders(t *testing.T) {
	homeDir := t.TempDir()
	previousHomeDir := C.Path.HomeDir()
	C.SetHomeDir(homeDir)
	t.Cleanup(func() { C.SetHomeDir(previousHomeDir) })

	providerFiles := map[string]string{
		"domain.txt":    "exact.example\n+.suffix.example\n",
		"ipcidr.txt":    "192.0.2.0/24\n",
		"classical.txt": "DOMAIN-KEYWORD,google\nDST-PORT,443\n",
	}
	for name, content := range providerFiles {
		if err := os.WriteFile(filepath.Join(homeDir, name), []byte(content), 0o644); err != nil {
			t.Fatalf("write provider %s: %v", name, err)
		}
	}

	yaml := []byte(fmt.Sprintf(`mode: rule
rule-providers:
  sc-domain:
    type: file
    behavior: domain
    format: text
    path: %s
  sc-ipcidr:
    type: file
    behavior: ipcidr
    format: text
    path: %s
  sc-classical:
    type: file
    behavior: classical
    format: text
    path: %s
rules:
  - RULE-SET,sc-domain,DIRECT
  - RULE-SET,sc-ipcidr,DIRECT,no-resolve
  - RULE-SET,sc-classical,DIRECT
`,
		strconv.Quote(filepath.Join(homeDir, "domain.txt")),
		strconv.Quote(filepath.Join(homeDir, "ipcidr.txt")),
		strconv.Quote(filepath.Join(homeDir, "classical.txt")),
	))

	cfg, err := config.Parse(yaml)
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	if len(cfg.Rules) != 3 {
		t.Fatalf("parsed rules = %d, want 3", len(cfg.Rules))
	}

	wantCounts := map[string]int{
		"sc-domain":    2,
		"sc-ipcidr":    1,
		"sc-classical": 2,
	}
	for name, wantCount := range wantCounts {
		provider, ok := cfg.RuleProviders[name]
		if !ok {
			t.Fatalf("rule provider %q missing", name)
		}
		if err := provider.Initial(); err != nil {
			t.Fatalf("initialize rule provider %q: %v", name, err)
		}
		if got := provider.Count(); got != wantCount {
			t.Fatalf("rule provider %q count = %d, want %d", name, got, wantCount)
		}
		if provider.Name() != name {
			t.Fatalf("rule provider name = %q, want %q", provider.Name(), name)
		}
	}
}
