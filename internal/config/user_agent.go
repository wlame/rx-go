package config

// UserAgent is the User-Agent rx's HTTP clients send (the webhook
// deliveries and every request of the viewer download): "rx/" and the
// version the binary reports with `rx --version`, so a receiver or a
// proxy log can tell rx's requests from other programs'. A release sends
// its tag ("rx/v1.4.0"), a build between tags its `git describe` text
// ("rx/v1.4.0-3-gabc1234-dirty"), and a build that carries no version
// "rx/dev".
func UserAgent(version string) string {
	if version == "" {
		version = "dev"
	}
	return "rx/" + version
}
