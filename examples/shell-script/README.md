# Shell script

Package the script (with the executable bit set) in a `.tar.gz` and attach it with a `SHA256SUMS`
file. Tuck never runs install scripts; it only unpacks the archive and links the executable.

```sh
chmod +x myscript
tar czf myscript-1.0.0.tar.gz myscript
shasum -a 256 myscript-1.0.0.tar.gz > SHA256SUMS
```
