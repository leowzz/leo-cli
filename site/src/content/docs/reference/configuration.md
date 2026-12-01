---
title: 配置字段
description: 查看 leo-cli YAML 配置中的全部字段及其含义。
---

默认配置文件是 `~/.config/leo-cli/config.yaml`。完整示例：

```yaml
repo:
  roots:
    - ~/work
    - $HOME/src
docker:
  registries:
    it: source-registry.example.com
    t: mirror-registry.example.com
time:
  zones:
    - +9
    - +0
    - America/Los_Angeles
clipboard:
  base_url: https://clipboard.example.com
  token: replace-with-a-long-random-token
  search_interval: 100ms
otp:
  accounts:
    gmail:
      default_mailbox: personal
      mailboxes:
        personal:
          email: you@gmail.com
          app_password: "replace-with-personal-app-password"
        work:
          email: you.work@gmail.com
          app_password: "replace-with-work-app-password"
proj:
  mc:
    match: demo_01
    logs:
      - runtime/logs
      - /docker-runtime
```

## `repo`

`repo.roots` 是 `leo repo reindex` 扫描的目录列表。每个值都会展开 home、环境变量和相对路径。

## `docker`

`docker.registries` 将短 alias 映射到 registry hostname。`leo docker copy` 可以在源或目标引用中使用这些 alias。

## `time`

`time.zones` 是 `leo time` 主要结果之后额外打印的时区列表。每项可以是 `+9` 形式的 UTC offset 或 IANA 时区名。

## `clipboard`

`clipboard.base_url` 是 Maccy server 的地址，`leo clip` 会请求其 `/v1/entries` 接口。`clipboard.token` 是服务端 `auth` 中对应的 bearer secret。`clipboard.search_interval` 控制 TUI 输入停止后自动搜索的防抖间隔，默认是 `100ms`。建议使用足够长的随机 token，并限制配置文件权限。

## `otp`

1. 为要查询的 Gmail 账号开启两步验证。详见 Google 的[应用专用密码说明](https://support.google.com/accounts/answer/185833?hl=zh-Hans)。
2. 登录该账号，打开[创建和管理应用专用密码](https://myaccount.google.com/apppasswords)，为 `leo-cli` 创建一个密码。
3. 在 `otp.accounts.gmail.mailboxes` 下给该邮箱取一个名字，填写完整的 Gmail 地址 `email` 和刚生成的 `app_password`。密码保存在本地配置文件里，请限制文件访问权限。

`leo otp example -a gmail --mailbox work -u testuser --wait 30s` 查询名为 `work` 的 Gmail 邮箱。省略 `--mailbox` 时使用 `default_mailbox`；只配置一个邮箱时可以省略默认项。旧版直接写在 `otp.accounts.gmail` 下的 `email` 和 `app_password` 仍可用于单邮箱。

关键词可出现在发件人、主题或正文；`-u` 按收件人过滤。默认按收件时间查最近 3 分钟，用 `-m 5` 可改为 5 分钟；默认找 6 位数字，用 `-c 4d` 可改为 4 位。结果每封邮件一行，依次显示本地发送时间、距现在的分钟数（如 `-5m`）和验证码。等待期间只追加新结果，不重绘已输出的行。

`leo otp example -a gmail -u testuser --watch` 会一直监听邮箱，按 Ctrl+C 退出。命令先查一次，再收到新邮件通知时查询，并每分钟做一次兜底检查。断线会自动重连。`--wait 30s` 适合短时等待，会在每轮查询结束后等 2 秒再查。两种模式不能同时使用。

在交互终端中，`--watch` 会原地更新仍在屏幕上的验证码行的距今分钟数。重定向或通过管道输出时，每行保留首次打印时的分钟数。

`leo otp example -a gmail -u testuser -O` 逐封输出本地发送时间、标题和解码后的正文，有无验证码均可。省略关键词会自动进入邮件列表模式；例如 `leo otp -a gmail -u testuser -m 30` 列出最近 30 分钟发给该收件人的邮件，省略 `-u` 则不筛选收件人。邮件列表默认查最近 5 分钟，可用 `-m` 覆盖，也可以搭配 `--wait`。正文优先显示纯文本，只有 HTML 时会转成文本。

加 `--debug` 可在 stderr 查看连接进度和每轮筛选统计。调试信息不包含密码、邮件正文或验证码。

## `proj`

`proj` 的每个 key 是项目名和默认目录匹配字符串。可选的 `match` 可覆盖目录匹配字符串；`logs` 列出从项目根解析的日志目录。`leo log --project NAME` 使用项目 key 严格选择配置。
