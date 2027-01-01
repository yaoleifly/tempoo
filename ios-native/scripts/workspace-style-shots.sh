#!/bin/zsh
# Build the app for the simulator and shoot the Agents home's workspace
# styles (More › Group and Sort › Workspace Style: title, chips, cards, deck) over a Mac with many
# workspaces, dark, and cards in light. Uses a simulator of its own
# (created and deleted here), so a phone someone else booted is left alone.
set -euo pipefail
export DEVELOPER_DIR=/Applications/Xcode.app/Contents/Developer
cd ${0:a:h}/..
xcodegen -q >/dev/null
DD=~/runs/wsstyle-dd
xcodebuild -project Alma.xcodeproj -scheme Alma -configuration Debug \
  -destination 'generic/platform=iOS Simulator' -derivedDataPath $DD -skipPackagePluginValidation -skipMacroValidation CODE_SIGNING_ALLOWED=NO build -quiet 2>&1 | grep -E "error" | head -40 || true
APP=$(ls -d $DD/Build/Products/Debug-iphonesimulator/Alma.app)
S=~/runs/wsstyle-shots; rm -rf $S; mkdir -p $S
rt=$(xcrun simctl list runtimes available | grep -oE 'com\.apple\.CoreSimulator\.SimRuntime\.iOS-[0-9-]+$' | tail -1)
udid=$(xcrun simctl create wsstyle-shots-$$ "iPhone 17 Pro" $rt)
trap 'xcrun simctl shutdown $udid 2>/dev/null; xcrun simctl delete $udid 2>/dev/null' EXIT
xcrun simctl boot $udid
xcrun simctl bootstatus $udid -b >/dev/null
xcrun simctl install $udid $APP
bid=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' $APP/Info.plist)
for lang in ${=LANGS:-en}; do
  xcrun simctl spawn $udid defaults write $bid AppleLanguages -array $lang
  for shot in dark:title light:title dark:chips dark:cards dark:deck light:cards light:deck; do
    mode=${shot%%:*} style=${shot#*:}
    xcrun simctl ui $udid appearance $mode
    xcrun simctl terminate $udid $bid 2>/dev/null || true
    env SIMCTL_CHILD_ALMA_DEV_SCREEN=herdr SIMCTL_CHILD_ALMA_DEV_NO_SAFE_MODE=1 SIMCTL_CHILD_ALMA_DEV_HERDR_SPACES=1 \
      xcrun simctl launch $udid $bid -agents.workspaceStyle $style >/dev/null
    sleep ${WAIT:-8}
    xcrun simctl io $udid screenshot "$S/$lang-$mode-$style.png" >/dev/null 2>&1
  done
done
ls $S
