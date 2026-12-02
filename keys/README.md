# Trusted signing keys

A site server installs a config package only if it is signed by a key whose
public half is in its trust directory (`tbs-server -trust`, default `keys/`).
See PLAN.md §15.

- `make dev-key` creates this machine's **dev** signing key in
  `~/.config/tbs-eng/dev-signing.key` (never commit it) and puts its public
  key here as `dev-<host>-<key id>.pub`.
- Public keys are safe to commit. Private keys (`*.key`) never are; `.gitignore`
  blocks them here.
- Production key custody (who holds the Norditech key, on what) is an open
  question (PLAN.md §12).
