# Security

Report a vulnerability through [GitHub security advisories](https://github.com/shanja-glinka/breans-speech/security/advisories/new), not in a public issue.

What the program promises:

- Audio and text stay on the computer. The only outgoing requests download files that are pinned by digest.
- The socket accepts only the current OS user. TCP is off by default, works only on the loopback address and needs a token.
- An agent reads only the folders it was given.
- Engines run as separate processes with a memory limit and without network code. They are not sandboxed by the operating system.
