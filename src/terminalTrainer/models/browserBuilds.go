package models

import (
	"os"
	"strings"
)

// BrowserBuilds is where templates are built for the machines of the
// learner's browser: the build service (local-machine-image template-builds/)
// with its key, and the public address of the bucket its layers are in.
type BrowserBuilds struct {
	ServiceURL, APIKey, LayersURL string
}

// BrowserBuildsFromEnv reads LABINUX_BUILDS_URL, LABINUX_BUILDS_API_KEY and
// LABINUX_BUILDS_LAYERS_URL. The one reader of them.
func BrowserBuildsFromEnv() BrowserBuilds {
	return BrowserBuilds{
		ServiceURL: strings.TrimRight(os.Getenv("LABINUX_BUILDS_URL"), "/"),
		APIKey:     os.Getenv("LABINUX_BUILDS_API_KEY"),
		LayersURL:  strings.TrimRight(os.Getenv("LABINUX_BUILDS_LAYERS_URL"), "/"),
	}
}

// Enabled is whether all three are set: a layer is of use only when it can be
// asked for and fetched.
func (b BrowserBuilds) Enabled() bool {
	return b.ServiceURL != "" && b.APIKey != "" && b.LayersURL != ""
}
