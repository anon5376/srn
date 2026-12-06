# Build the SRN patches for Firefox

Set `SRN_FIREFOX` to your mozilla-central checkout. See `apply.sh` for the base revision. Bootstrap the Mozilla build dependencies and configure a local `mozconfig` with `obj-srn` as the object directory. Run `./build.sh` from this directory. Use unofficial branding when distributing a modified build.
