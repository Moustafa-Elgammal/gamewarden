# Recording the terminal demo

`scripts/demo.sh` plays a 60 second demo for the landing page. It starts the compose demo, types
each command, runs it for real and shows a read, a sale, a daily cap refusal and a cooldown.

Check the script first without pauses: `DEMO_FAST=1 scripts/demo.sh`.

## Record

Use a terminal 80 columns by 24 rows, and stop anything on port 8080.

```bash
brew install asciinema agg imagemagick        # or: pipx install asciinema
asciinema rec demo.cast --cols 80 --rows 24 -c scripts/demo.sh
agg --font-size 11 --font-family "JetBrains Mono" demo.cast demo.gif
convert demo.gif -coalesce -background "srgb(40,42,54)" -gravity center -extent 600x400 +repage \
  -layers OptimizeTransparency demo.gif     # pad to 600x400 with the terminal background
```

The published GIF is 600 by 400 pixels: the terminal rendered at font size 11 (541 by 385)
and padded, so the text stays sharp instead of being scaled.

`demo.cast` plays on asciinema.org (`asciinema upload demo.cast`) and `demo.gif` embeds in the README
and in posts. Keep the GIF under 2 MB; if it is larger, raise `--speed` to 1.2.

Alternative with [VHS](https://github.com/charmbracelet/vhs): a tape that runs `scripts/demo.sh`
and sets `Set Width 1100`, `Set Height 600`, `Set FontSize 18`, then `Sleep 70s`.

## Where it is used

The recording is `site/public/demo.gif` (landing page and README) with `site/public/demo.cast` beside it.
To re-record after the demo changes, run the two commands above and replace both files.
