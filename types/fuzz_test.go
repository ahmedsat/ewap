package types_test

import (
	"testing"

	"github.com/ahmedsat/ewap/types"
)

func FuzzParseJID(f *testing.F) {
	seeds := []string{
		"201234567890@s.whatsapp.net",
		"12345678901234@g.us",
		"status@broadcast",
		"1111111111.5:3@s.whatsapp.net",
		"201234567890:12@s.whatsapp.net",
		"a@b",
		"",
		" ",
		"@@",
		"a@b@c",
		"user@",
		"@g.us",
		".",
		"a.1:2:3@s.whatsapp.net",
		"x.99999999999999999999:1@g.us",
		"١٢٣٤٥٦٧٨٩٠@s.whatsapp.net",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		jid, err := types.ParseJID(s)
		if err != nil {
			return
		}
		if jid.User == "" || jid.Server == "" {
			t.Fatalf("ParseJID(%q) succeeded with incomplete JID %+v", s, jid)
		}
		// Round-trip: String() is documented to be reparable, and the
		// result must describe the same entity.
		s2 := jid.String()
		jid2, err := types.ParseJID(s2)
		if err != nil {
			t.Fatalf("ParseJID(%q) = %+v, whose String() %q does not reparse: %v", s, jid, s2, err)
		}
		if jid2 != jid {
			t.Fatalf("ParseJID(%q) = %+v -> %q -> %+v", s, jid, s2, jid2)
		}
	})
}

func FuzzNormalizePhone(f *testing.F) {
	seeds := []string{
		"+201234567890",
		"(201) 234-5678",
		"201 234 5678",
		"+1-202-555-0187",
		"123",
		"",
		"abc",
		"٢٠١٢٣٤٥٦٧٨٩٠",
		"+" + string(make([]byte, 100)),
	}
	for _, s := range seeds {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		user, err := types.NormalizePhone(s)
		if err != nil {
			return
		}
		if len(user) < 5 || len(user) > 20 {
			t.Fatalf("NormalizePhone(%q) = %q, out of range", s, user)
		}
		for _, r := range user {
			if r < '0' || r > '9' {
				t.Fatalf("NormalizePhone(%q) = %q contains %q", s, user, r)
			}
		}
		// Idempotent on its own output.
		again, err := types.NormalizePhone(user)
		if err != nil {
			t.Fatalf("NormalizePhone(%q) = %q is rejected: %v", s, user, err)
		}
		if again != user {
			t.Fatalf("NormalizePhone(%q) = %q, renormalized to %q", s, user, again)
		}
	})
}

func FuzzParseUserJID(f *testing.F) {
	f.Add("+201234567890")
	f.Add("(201) 234-5678")
	f.Add("")
	f.Add("1234")
	f.Fuzz(func(t *testing.T, s string) {
		jid, err := types.ParseUserJID(s)
		if err != nil {
			return
		}
		if !types.IsUser(jid) {
			t.Fatalf("ParseUserJID(%q) = %v, not a user JID", s, jid)
		}
		back, err := types.ParseJID(jid.String())
		if err != nil {
			t.Fatalf("ParseUserJID(%q) produced %q which does not reparse: %v", s, jid.String(), err)
		}
		if back != jid {
			t.Fatalf("round trip mismatch: %v -> %v", jid, back)
		}
	})
}
