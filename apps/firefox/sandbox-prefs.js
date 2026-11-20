// Default-branch prefs, mounted read-only into the image's defaults/pref/ by the launcher. They are
// not written into the profile, so a --profile-dir host profile is left as it was found.
//
// Goal: look like a common machine, with the clock in the exit city's timezone (TZ is set by the
// launcher). Firefox's own settings only.

// Fingerprinting protection with every target on except the UTC clock. privacy.resistFingerprinting
// would force all targets, JSDateTimeUTC included, and ignore the overrides, hence it stays off.
// Spoofed by the targets: Windows user agent/platform/oscpu/appversion, hardware concurrency,
// screen/window/pixel ratio, WebGL render info, locale, timer precision, colour scheme, media devices.
pref("privacy.fingerprintingProtection", true);
pref("privacy.fingerprintingProtection.overrides", "+AllTargets,-JSDateTimeUTC");
pref("privacy.resistFingerprinting", false);

// Window sizes snap to common buckets (grey margins around the page).
pref("privacy.resistFingerprinting.letterboxing", true);

// Accept-Language en-US, en; also stops the "spoof English?" prompt.
pref("privacy.spoof_english", 2);

// Leaks the seal cannot see.
pref("media.peerconnection.ice.default_address_only", true);
pref("media.peerconnection.ice.no_host", true);
pref("geo.enabled", false);
