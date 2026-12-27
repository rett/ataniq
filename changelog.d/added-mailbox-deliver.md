- `ataniq-intake` has two more subcommands, the two halves of a delivery into the
  read-only mailbox folder of a managed lead. `deliver --socket PATH --project
  NAME --role NAME --kind result|log|letter --nonce HEX [--escape-log] FILE`
  sends one file and prints `delivered NUMBER`, `refused WORD` or, when the
  connection was lost after the file went out, `unclear`; the same command again
  is then safe. `mail-serve --project NAME --role NAME` serves one connection on
  the lead's side and refuses outside its view. It writes a new file, whole or
  not at all, checks the text and never repairs it, puts a first line before a
  letter and a log that says they approve nothing, and never removes a file. A
  result is one JSON object without a place for free text, and its key `request`
  names the request that it answers. No unit starts
  `mail-serve` yet, so nothing is delivered today.
