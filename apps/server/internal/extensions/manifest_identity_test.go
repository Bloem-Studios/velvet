package extensions

import "testing"

func TestValidIdentityURLs(t *testing.T) {
	t.Parallel()
	base := Manifest{Resources: []string{MetadataProviderResource},
		HTTPBroker: &HTTPBrokerDeclaration{AllowedHosts: []string{"www.babepedia.com"}}}
	good := base
	good.IdentityURLs = []string{"https://www.babepedia.com/babe/{id}"}
	if !validIdentityURLs(good) {
		t.Fatal("profile pattern on the broker host must be valid")
	}
	for _, pattern := range []string{"http://www.babepedia.com/babe/{id}", "https://other.example/babe/{id}",
		"https://www.babepedia.com/babe/{id}/x", "https://www.babepedia.com/{id}/{id}", "https://www.babepedia.com/babe?q={id}"} {
		bad := base
		bad.IdentityURLs = []string{pattern}
		if validIdentityURLs(bad) {
			t.Fatalf("%s accepted", pattern)
		}
	}
	noBroker := Manifest{Resources: []string{MetadataProviderResource}, IdentityURLs: good.IdentityURLs}
	if validIdentityURLs(noBroker) {
		t.Fatal("identity URLs need the broker hosts")
	}
}
