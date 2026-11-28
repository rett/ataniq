# Static files

Everything in this directory is copied to the root of the built site, unchanged. File names use
letters, digits, dot, hyphen and underscore. The generator leaves this maintainer README out of the published output.

Two files belong here and are not here yet.

1. The Search Console verification file, named `google` followed by the token and `.html`. The site
   owner downloads it from Search Console (URL-prefix property, HTML file method) and commits it here
   unchanged. Nobody else can create the token, and none is invented in this branch.
2. The Open Graph image, 1200x630, PNG, text only, for example `og.png`. When it is committed, add
   `"og_image": "og.png"` to `site/site.json`.

The generator never makes either file.
