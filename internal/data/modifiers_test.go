package data

import (
	"testing"
)

func TestLoadAttrFixAndSizeFixFromFork(t *testing.T) {
	root, err := Open("../../third_party/rathenaThailand/db/pre-re")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	attr, err := root.LoadAttrFix()
	if err != nil {
		t.Fatalf("LoadAttrFix: %v", err)
	}
	// Neutral hitting Ghost 1 is 25% in pre-renewal attr_fix.yml.
	if got := attr.Ratio(1, "Neutral", "Ghost"); got != 25 {
		t.Fatalf("Neutral->Ghost1 = %d, want 25", got)
	}
	if got := attr.Apply(200, 1, "Neutral", "Ghost"); got != 50 {
		t.Fatalf("Apply(200, Neutral->Ghost1) = %d, want 50", got)
	}
	// Water hitting Fire 1 is 150%.
	if got := attr.Ratio(1, "Water", "Fire"); got != 150 {
		t.Fatalf("Water->Fire1 = %d, want 150", got)
	}

	sizes, err := root.LoadSizeFix()
	if err != nil {
		t.Fatalf("LoadSizeFix: %v", err)
	}
	// Base db/size_fix.yml: Dagger is 100/75/50.
	if got := sizes.Ratio("Dagger", "Large"); got != 50 {
		t.Fatalf("Dagger->Large = %d, want 50", got)
	}
	// Pre-re override db/pre-re/size_fix.yml: Whip Large is 50 (base Whip Small is 75).
	if got := sizes.Ratio("Whip", "Large"); got != 50 {
		t.Fatalf("Whip->Large = %d, want 50", got)
	}
	if got := sizes.Ratio("Whip", "Small"); got != 75 {
		t.Fatalf("Whip->Small = %d, want 75", got)
	}
	// Pre-re override db/pre-re/size_fix.yml: Knuckle is 100/75/50.
	if got := sizes.Ratio("Knuckle", "Medium"); got != 75 {
		t.Fatalf("Knuckle->Medium = %d, want 75", got)
	}
}
