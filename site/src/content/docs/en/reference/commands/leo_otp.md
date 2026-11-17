---
title: "leo otp"
description: "Command reference generated from the leo CLI command tree."
---

> This page is generated from the Cobra command tree.

## leo otp

Find recent email verification codes

### Synopsis

Find verification codes in recent inbox mail. Match KEYWORD in the sender, subject or body.
Print the local send time and code, one line per matching email.
Configure Gmail mailboxes under otp.accounts.gmail in ~/.config/leo-cli/config.yaml.

```
leo otp KEYWORD [flags]
```

### Examples

```
  leo otp example -a gmail --mailbox work -u testuser --wait 30s
  leo otp '登录验证码' -u testuser -m 5 -c 4d
```

### Options

```
  -a, --account string   Mail provider (gmail) (default "gmail")
  -c, --code string      Code format, for example 4d for four digits (default "6d")
      --debug            Show connection and filtering diagnostics on stderr
  -h, --help             help for otp
      --mailbox string   Select a mailbox by its name in config.yaml
  -m, --minutes int      Look back this many minutes (default 3)
  -u, --user string      Match this text in the recipient
      --wait duration    Keep checking for new mail for this duration, for example 30s
```

### Options inherited from parent commands

```
  -v, --version   Print version
```

### SEE ALSO

* [leo](../leo/)	 - Personal command-line tools

