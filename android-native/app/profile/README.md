# Which code runs every day

Three lists decide how the release build lays its code out (postmortem/545):

- `../src/main/baseline-prof.txt`: what is compiled at install. Patterns; new code is covered by itself.
- `../src/main/baselineProfiles/everyday-prof.txt`: which of it everyday use runs. ART puts these methods next to each other in the compiled file.
- `startup-prof.txt.gz`: the classes and methods R8 puts first in the dex. Exact names only, so it is kept packed; `unpackStartupProfile` in `app/build.gradle.kts` unpacks it for release builds.

Code missing from the last two still compiles and runs at full speed. It only
lies further away, so the lists need a new recording now and then, not with
every change.

To record again:

1. Build an APK whose names are the source's (not minified), and take
   `assets/dexopt/*` out of it: the profile installer would mix the shipped
   list into the recording. Install it without a `.dm`.
2. Use the app on a rooted emulator: start, home, chat list, a chat, the
   agents, settings, sheets, menus. After each step `kill -USR1 <pid>` makes
   ART write its profile.
3. Read it with `profman --dump-classes-and-methods` from
   `/data/misc/profiles/cur/0/me.yetone.alma/primary.prof`.
4. `$$ExternalSyntheticLambda` lines are made by the build and match nothing:
   drop them.
