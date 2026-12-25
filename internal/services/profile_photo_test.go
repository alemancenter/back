package services

import (
	"encoding/json"
	"testing"
)

func TestProfilePhotoPathIsNotClientWritable(t *testing.T) {
	var in UpdateProfileInput
	if err := json.Unmarshal([]byte(`{"name":"x","profile_photo_path":"private/attachments/a.pdf"}`), &in); err != nil {
		t.Fatal(err)
	}
	if in.ProfilePhotoPath != nil {
		t.Fatalf("client set the photo path to %q", *in.ProfilePhotoPath)
	}
}

func TestOnlyUploadedProfilePhotosAreDeletable(t *testing.T) {
	for path, want := range map[string]bool{
		"profiles/abc.jpg":                      true,
		"storage/profiles/abc.jpg":              true,
		"private/attachments/exam.pdf":          false,
		"profiles/../private/attachments/x.pdf": false,
		"profiles/sub/../../private/x.pdf":      false,
		"https://lh3.googleusercontent.com/a/b": false,
		"/etc/passwd":                           false,
		"profiles":                              false,
		"":                                      false,
	} {
		if got := IsOwnedProfilePhoto(path); got != want {
			t.Errorf("IsOwnedProfilePhoto(%q)=%v want %v", path, got, want)
		}
	}
}
