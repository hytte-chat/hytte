# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub:
**[Report a vulnerability](https://github.com/hytte-chat/hytte/security/advisories/new)**
(Security tab → "Report a vulnerability"). Don't open a public issue for it.

Include what you found, how to reproduce it, the version (`hytte -v`) and the
impact you see. You'll get an answer within a week; fixes for confirmed
issues are released as soon as they are ready, and you're credited in the
advisory unless you'd rather not be.

## Supported versions

Only the latest release gets security fixes. Before 1.0 there are no
maintenance branches: please upgrade.

## Security model in short

hytte encrypts messages, reactions, files and link previews end to end in
the browser. The server stores ciphertext and can't read conversations. It
does see metadata: who is in which conversation, who sent a message when,
message sizes, reactions' existence, profiles (names, avatars), optional
user email addresses (visible only to the user and admins) and IP addresses.
When optional SMTP delivery is enabled, one-time 24-hour setup and email-verification
links transit the configured SMTP server; message content is never emailed.

What end-to-end encryption in a web app can't protect against: the server
delivers the JavaScript that does the encryption. Whoever controls the server
(or its TLS) could ship code that leaks keys. hytte is built for teams that
run their own server or trust whoever runs it, and it limits the damage of a
compromised *database*, backup or hosting provider, not of a malicious
operator. Verify people's safety numbers to rule out a server swapping keys.

In scope: anything that lets someone read or forge messages, impersonate a
user, get around login, MFA or admin checks, reach files or data they
shouldn't, or run code in another user's browser (XSS, CSP bypasses).
