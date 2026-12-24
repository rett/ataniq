- The authority host's no-AI check now reads a file that a bare `import NAME`
  in an imported Caddyfile can load. It passed over every name without a dot or
  a glob character as a snippet's name, so a file of that name beside the
  importing file was never read. It now looks beside the file: a file there is
  scanned like any imported file (a provider-key placeholder or an outbound
  `reverse_proxy` target is a finding, a link to nothing or a folder is
  incomplete), and a name with no such file is still a snippet's name.
