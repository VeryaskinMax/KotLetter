class Kotletter < Formula
  desc "Native macOS email client for multiple IMAP accounts"
  homepage "https://github.com/VeryaskinMax/KotLetter"
  url "https://github.com/VeryaskinMax/KotLetter/releases/download/v1.2.6/KotLetter-1.2.6-source.zip"
  version "1.2.6"
  sha256 "aff302fa5a486fd001f0a9f2f10f8a6d28e190f2e16f0a2990083f9e3fc298d1"
  license "MIT"

  depends_on "go" => :build
  depends_on arch: :arm64
  depends_on macos: :sonoma

  # Go verifies downloaded modules against the release's go.sum.
  allow_network_access! :build

  def install
    # Keep the developer's signing configuration and OAuth overrides out of local builds.
    ENV["HOME"] = buildpath/".home"
    ENV["GOTOOLCHAIN"] = "local"
    ENV["CGO_ENABLED"] = "1"
    ENV.delete("KOTLETTER_GOOGLE_CLIENT_ID")
    ENV.delete("KOTLETTER_MICROSOFT_CLIENT_ID")
    system "sh", "macos/build.sh"
    libexec.install "macos/.build/products.noindex/KotLetter.app"
    (bin/"kotletter").write <<~SH
      #!/bin/sh
      exec /usr/bin/open "#{opt_libexec}/KotLetter.app" "$@"
    SH
  end

  def caveats
    <<~EOS
      Quit any other copy of KotLetter before launching this build with 'kotletter'.
      This build uses ad hoc signing and direct access to Keychain.
    EOS
  end

  test do
    app = libexec/"KotLetter.app"
    assert_path_exists app/"Contents/MacOS/kotletter-mail"
    assert_equal version.to_s, shell_output("/usr/bin/plutil -extract KotLetterVersion raw '#{app}/Contents/Info.plist'").strip
    system "/usr/bin/codesign", "--verify", "--deep", "--strict", app
  end
end
