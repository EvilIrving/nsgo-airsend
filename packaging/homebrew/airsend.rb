cask "airsend" do
  arch arm: "arm64", intel: "x64"

  version "1.1.0"
  sha256 arm:   "824f5638937152a0f90675b2abe2bd6f7fe3242aa77f38ad07cba61a484a1af3",
         intel: "703fb5e7c475a967f21a2c0193fe7e765abab252879df0e8cbf608d922d58396"

  url "https://github.com/EvilIrving/nsgo-airsend/releases/download/v#{version}/airsend-#{version}-macos-#{arch}.dmg"
  name "AirSend"
  desc "Local file, Live Photo, and clipboard transfer over mutual TLS 1.3"
  homepage "https://airsend.onecat.work/"

  depends_on macos: ">= :sonoma"

  app "AirSend.app"

  zap trash: [
    "~/Library/Application Support/work.onecat.airsend",
    "~/Library/Preferences/work.onecat.airsend.plist",
  ]
end
