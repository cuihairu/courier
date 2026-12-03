package aggregation

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestCodeTableMatchesContractFixture is the contract test skeleton (server-side reference implementation):
// the gateway codeTable is reconciled with the frozen error table fixture in both directions; any addition or drift fails.
// Fixture source: docs/contract/errors.md error table v9 (kept in sync with each endpoint's enumeration via tools/contractgen).
func TestCodeTableMatchesContractFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "contract", "fixtures", "errors.json"))
	if err != nil {
		t.Fatalf("读 fixture: %v", err)
	}
	var f struct {
		Version int `json:"version"`
		Codes   []struct {
			Code      string `json:"code"`
			HTTP      int    `json:"http"`
			Retryable bool   `json:"retryable"`
		} `json:"codes"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("解析 errors.json: %v", err)
	}
	if f.Version != 9 {
		t.Fatalf("fixture version = %d,期望 9(升版需走契约变更流程)", f.Version)
	}

	for _, row := range f.Codes {
		spec, ok := codeTable[row.Code]
		if !ok {
			t.Errorf("网关缺冻结码 %s", row.Code)
			continue
		}
		if spec.status != row.HTTP || spec.retryable != row.Retryable {
			t.Errorf("%s 网关映射 (%d,%v) ≠ fixture (%d,%v)",
				row.Code, spec.status, spec.retryable, row.HTTP, row.Retryable)
		}
	}
	if len(codeTable) != len(f.Codes) {
		t.Errorf("codeTable 有 %d 码,fixture 有 %d;网关多出的码须先入契约表", len(codeTable), len(f.Codes))
	}
}
