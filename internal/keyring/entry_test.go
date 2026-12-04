package keyring

import (
	"errors"
	"reflect"
	"testing"
)

func TestCheckFolder(t *testing.T) {
	for _, ok := range []string{"", "/a/b", "/"} {
		if err := CheckFolder(ok); err != nil {
			t.Errorf("CheckFolder(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"a/b", "/a/../b", "/a/", "/a//b", "/a/./b", "/a\x00b"} {
		if err := CheckFolder(bad); err == nil {
			t.Errorf("CheckFolder(%q) = nil, want an error", bad)
		}
	}
	if err := CheckFolder("/a/\xff"); !errors.Is(err, ErrBadFolder) {
		t.Errorf("CheckFolder(invalid UTF-8) = %v, want ErrBadFolder", err)
	}
}

func TestUnique(t *testing.T) {
	a, b, c := Entry{Global, "A"}, Entry{"/a", "A"}, Entry{Global, "C"}
	got := unique([]Entry{a, b, a, c, b})
	if want := []Entry{a, b, c}; !reflect.DeepEqual(got, want) {
		t.Errorf("unique = %q, want %q", got, want)
	}
	if got := unique(nil); len(got) != 0 {
		t.Errorf("unique(nil) = %q, want none", got)
	}
}
