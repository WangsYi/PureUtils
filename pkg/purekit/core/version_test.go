package core

import "testing"

func TestShortVersion(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"v1.2.3", "1.2.3"},
		{"V2.0.0-beta.1", "2.0.0-beta.1"},
		{" 1.0.0 ", "1.0.0"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := ShortVersion(tc.in); got != tc.want {
			t.Errorf("ShortVersion(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCompareAndIsNewerVersion(t *testing.T) {
	if c := CompareVersions("1.0.0", "v1.0.0"); c != 0 {
		t.Fatalf("CompareVersions(1.0.0, v1.0.0) = %d, want 0", c)
	}
	if !IsNewerVersion("1.0.0", "v1.0.1") {
		t.Fatal("expected v1.0.1 > 1.0.0")
	}
	if !IsNewerVersion("v1.0.9", "v1.1.0") {
		t.Fatal("expected v1.1.0 > v1.0.9")
	}
	if !IsNewerVersion("1.10.0", "1.11.0") {
		t.Fatal("expected 1.11.0 > 1.10.0")
	}
	if IsNewerVersion("v1.2.0", "v1.1.9") {
		t.Fatal("expected v1.1.9 not newer than v1.2.0")
	}
	if !IsNewerVersion("v1.2.0-beta.1", "v1.2.0") {
		t.Fatal("expected release v1.2.0 > prerelease v1.2.0-beta.1")
	}
	if !IsNewerVersion("v1.2.0-alpha.9", "v1.2.0-alpha.10") {
		t.Fatal("expected alpha.10 > alpha.9")
	}
	if IsNewerVersion("v1.2.0", "v1.2.0-rc.1") {
		t.Fatal("expected prerelease not newer than final release")
	}
	if IsNewerVersion("1.0.0", "") {
		t.Fatal("expected empty latest version not newer")
	}
	if !IsNewerVersion("1.7.1", "v1.8.0-beta.1") {
		t.Fatal("expected v1.8.0-beta.1 > 1.7.1")
	}
	if !IsNewerVersion("1.8.0-beta.1", "v1.8.0-beta.2") {
		t.Fatal("expected v1.8.0-beta.2 > 1.8.0-beta.1")
	}
	if !IsNewerVersion("1.8.0-beta.2", "v1.8.0") {
		t.Fatal("expected v1.8.0 > 1.8.0-beta.2")
	}
}

func TestReleaseTagAndFileVersionHelpers(t *testing.T) {
	if IsPrereleaseVersion("1.7.1") || IsPrereleaseVersion("v1.7.1") {
		t.Fatal("expected stable versions not to be prereleases")
	}
	if !IsPrereleaseVersion("1.8.0-beta.1") || !IsPrereleaseVersion("v2.0.0-rc.1") {
		t.Fatal("expected prerelease suffix detected")
	}

	validTags := []string{"v1.7.1", "1.7.1", "v1.8.0-beta.1", "V2.0.0-rc.2"}
	for _, tag := range validTags {
		if !IsSemverReleaseTag(tag) {
			t.Errorf("IsSemverReleaseTag(%q) = false, want true", tag)
		}
	}
	invalidTags := []string{"", "libmpv-tier1", "pureimage-codecs", "purerecord-engine", "v1.2", "v1.8.0-", "v1.8.0-beta..1", "v1.8.0 bad"}
	for _, tag := range invalidTags {
		if IsSemverReleaseTag(tag) {
			t.Errorf("IsSemverReleaseTag(%q) = true, want false", tag)
		}
	}

	if got := NumericFileVersion("v1.8.0-beta.1"); got != "1.8.0.0" {
		t.Fatalf("NumericFileVersion(v1.8.0-beta.1) = %q, want 1.8.0.0", got)
	}
	if got := NumericFileVersion("1.7.1"); got != "1.7.1.0" {
		t.Fatalf("NumericFileVersion(1.7.1) = %q, want 1.7.1.0", got)
	}
}

func TestEffectiveAppNameAndStandaloneEdition(t *testing.T) {
	orig := AppName
	defer func() { AppName = orig }()

	AppName = "PureUtils"
	if got := EffectiveAppName(); got != "PureUtils" || IsStandaloneEdition() {
		t.Fatalf("default AppName: got %q standalone=%v, want PureUtils/false", got, IsStandaloneEdition())
	}
	AppName = "  "
	if got := EffectiveAppName(); got != "PureUtils" || IsStandaloneEdition() {
		t.Fatalf("blank AppName: got %q standalone=%v, want PureUtils/false", got, IsStandaloneEdition())
	}
	AppName = "PureZip"
	if got := EffectiveAppName(); got != "PureZip" || !IsStandaloneEdition() {
		t.Fatalf("standalone AppName: got %q standalone=%v, want PureZip/true", got, IsStandaloneEdition())
	}
	AppName = `Pure/Bad\Name:01`
	if got := EffectiveAppName(); got != "PureBadName01" || !IsStandaloneEdition() {
		t.Fatalf("sanitized AppName: got %q standalone=%v, want PureBadName01/true", got, IsStandaloneEdition())
	}
}
