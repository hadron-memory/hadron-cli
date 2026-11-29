package billing

import "testing"

// hadron-cli#3311: --owner-me is not "your own ledger" in a limits prompt, and an
// empty organization id is no owner.
func TestOwnerLabelNeutralForOwnerMe3311(t *testing.T) {
	o := &ownerFlags{me: true}
	if got := o.label(nil); got != "your own account" {
		t.Errorf("label = %q, want a neutral %q", got, "your own account")
	}
}

func TestOwnerTextIgnoresAnEmptyOrgID3311(t *testing.T) {
	empty, org := "", "org1"
	if got := ownerText(&empty, nil); got != "an unknown owner" {
		t.Errorf("empty org id = %q", got)
	}
	if got := ownerText(&org, nil); got != "organization org1" {
		t.Errorf("org = %q", got)
	}
	if got := ownerText(nil, nil); got != "an unknown owner" {
		t.Errorf("nil = %q", got)
	}
}
