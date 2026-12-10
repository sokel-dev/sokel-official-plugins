# GitHub

把 GitHub 的项目维护搬进工作流：**各类 GitHub 机器人能做的事，这里都能拼出来**——
自动打标签分类、stale 清理、PR 评审回执、ChatOps 斜杠命令、发版通知、看板流转。
github.com 与 GitHub Enterprise Server 都支持。

## 凭证怎么配

### 在浏览器授权 GitHub App

管理员先在 Sokel 登记 GitHub App，并接入独立授权实例。在 GitHub 凭证里填写 `owner/repository` 并保存。打开授权对话框，将 App 安装到该仓库，再以仓库管理员身份完成授权。Sokel 向 GitHub 业务插件提供仅限该仓库的短期安装令牌。

### 个人访问令牌

GitHub 头像 → **Settings → Developer settings → Personal access tokens**。两种令牌都行：

| 令牌类型 | 勾什么 | 说明 |
|---|---|---|
| **经典令牌**（classic） | `repo`（私有仓库必需）、`workflow`（要触发 Actions）、`project`（要用看板） | 一把钥匙开所有仓库，最省事 |
| **细粒度令牌**（fine-grained） | 只选择需要访问的仓库，按操作授予 Contents、Issues 和 Pull requests 权限 | 查询 Actions 运行需要 Actions 读取权限。查询或回写提交状态需要相应的 Commit statuses 权限。 |

> 建议专门建一个机器人账号来发令牌。机器人以谁的身份说话，评论区就显示谁——
> 用自己的账号，同事会以为是你半夜在回 Issue。

⚠️ **细粒度令牌不会回报自己的权限范围**。所以凭证测试里「令牌权限范围」是空的属于正常，
不代表没权限。

### GitHub App 安装凭证

测试或团队自动化可用单独的 GitHub App。把 App 安装到所需仓库，在 Sokel 填 App 的客户端 ID（或 App ID）、安装 ID 和私钥。表单里的密钥框用一行 Base64 编码后的 PEM，通过凭证 API 可直接写入完整 PEM。此方式的个人访问令牌留空。插件在同一 GitHub 地址与安装身份下复用短期安装令牌，提前刷新，收到 401 时让下一次调用重新换令牌。

仓库列表在 App 模式下读取此安装授权的仓库，使用 GitHub 提供的顺序。个人访问令牌方式保留原筛选。

### GitHub Enterprise Server

「GitHub 地址」填实例根地址，如 `https://github.example.com`——**不用带 `/api/v3`**，插件会自己补。
（填了也没关系，会去重。）

### Webhook Secret（可选，配 Webhook 才要）

见下一节。

### 事件盯哪些仓库（可选，用轮询才要）

见下一节。

## 事件：两条路，二选一

想让「有人开了 Issue」这类事情触发工作流，有两条路。**只选一条**——两条都开，
同一个动作会各触发一次。

### 路一：Webhook（零延迟，推荐）

1. 在平台的凭证行上点「Webhook」，复制生成的地址；
2. GitHub 仓库 → **Settings → Webhooks → Add webhook**：
   - **Payload URL**：粘贴刚才那个地址
   - **Content type**：选 `application/json`（**不是** `x-www-form-urlencoded`，选错了插件解不出内容）
   - **Secret**：自己想一串，**同一串填回平台凭证的「Webhook Secret」**
   - **Which events**：选 "Let me select individual events"，勾上你要的（见下表）
3. 保存后 GitHub 会立刻发一条 ping，配置页上那一条显示绿勾就是通了。

需要勾哪些事件：

| 想要的事件 | 在 GitHub 勾 |
|---|---|
| 有新提交 | Pushes |
| 新 PR / PR 被合并 / 给 PR 打标签 | Pull requests |
| PR 有评审 | Pull request reviews |
| 新 Issue / Issue 被打标签 | Issues |
| Issue 或 PR 有新评论 | Issue comments |
| 有新发布 | Releases |
| 工作流失败 | Workflow runs |

启用「发送仓库变更信号」后，`repository_changed` 可用于同步 Issue、PR、评审撤销、检查、合并队列和发布状态。必须有签名密钥和 GitHub delivery ID。GitHub App 模式还要求事件来自该安装，请把平台回调地址填在 App 的 Webhook 设置里。收到事件后按仓库、编号或提交回读最新状态。分支 fork 产生的检查可能没有 PR 编号。

> **Secret 一定要填**。不填的话任何人只要知道那个地址就能往你的工作流里灌假事件。
> 平台侧凭证没配 Secret 时插件会跳过验签——这是为内网自建留的口子，公网仓库别这么用。

### 路二：轮询（不用碰 GitHub 的设置）

凭证里填「事件盯哪些仓库」，如 `sokel-dev/sokel,acme/infra`（逗号分隔）。填了才启动。

- 延迟约 1 分钟（GitHub 的活动流接口本身有约 60 秒缓存，轮更快也没用）；
- **插件刚启动时不会补发历史事件**——第一轮只记录游标，从第二轮起才推。
  所以刚配好之后要等一分钟，再去 GitHub 上制造一个动作来验证；
- 适合：没有仓库管理员权限、或者仓库在内网 GitHub 上不方便回调平台。

## 能拼出哪些机器人

| 想做的事 | 用什么 |
|---|---|
| **自动分类** 新 Issue 打标签、指派、进看板 | 触发器「新 Issue」→ 打标签 / 指派 / 加进看板 |
| **stale 清理** 很久没动的 Issue 先警告再关 | 定时 → Issue 列表（按 updated 正序）→ 发评论 → 改 Issue（关闭，原因选 `not_planned`） |
| **PR 评审回执** 跑检查然后把结论写回 PR 页面 | 触发器「新 PR」→ PR 改了哪些文件 → 你的检查 → 回写提交状态（用事件里的 `head_sha`） |
| **行内评审意见** | 提交评审，`comments` 填文件+行号 |
| **ChatOps** 在评论里打 `/deploy` | 触发器「PR 有新评论」→ 判 `author_association` 与 `is_bot` → 加表情 👀 → 干活 → 加表情 🚀 |
| **按提交检查再合并** | 查 PR → 读评审、检查运行和提交状态 → 按仓库规则决定是否合并（`expect_sha` 填刚检查的 `head_sha`） |
| **开 PR 的机器人**（改依赖、回合补丁） | 建分支 → 写文件 → 开 PR → 请人评审 |
| **发版通知** | 触发器「有新发布」→ 发消息 |
| **CI 看门狗** | 触发器「工作流失败」→ 运行的作业 → 作业日志 → 开 Issue 或通知 |

## 读取评审与 CI

- `pr_reviews_list` 按 PR 编号分页读取评审。结果包含已撤销、待提交的评审，以及评审对应的提交。
- `commit_checks_list` 用完整提交 SHA 查询检查运行，结果包含报告检查的 GitHub App、进度和结论。查询私有仓库时，给 GitHub App 授予 **Checks → Read-only**。用细粒度个人令牌时，可以查询 Actions 运行和提交状态。`commit_statuses_list` 返回的状态按时间倒序排列，同一上下文可能出现多条记录。
- 三个查询都用 `has_more` 判断是否还有下一页。没有状态或状态尚未完成时，继续等待仓库要求的结果。合并请求带 `expect_sha`，让 GitHub 在提交变化时拒绝本次操作。结果不确定时先查 PR，再决定是否重试。

## 几个会让人卡住的地方

- **Issue 列表里混着 PR**。GitHub 的 Issue 接口本来就会把 PR 一起返回。这个插件**默认帮你剔掉**了
  （出参 `dropped_prs` 告诉你剔了几条）；要连 PR 一起要，打开「把 PR 也算进来」。
- **`closed` 不等于 `merged`**。关掉不合也是 closed。所以「PR 被合并」是单独一个事件，
  别拿「PR 关闭」去代替。
- **给 PR 发普通评论用「发评论」**，和 Issue 是同一个操作——GitHub 两者共用评论接口。
  只有**针对 diff 某一行**的评论才走「提交评审」。
- **行内评论的行号必须落在这次 diff 动过的行上**，否则整条评审被拒（不是那一条被忽略）。
  拿不准就先用「PR 改了哪些文件」打开 `with_patch` 看看 diff 里有哪些行。
- **回写提交状态要用 PR 的 `head_sha`**，不是合并提交的 sha——写错地方的状态不会出现在 PR 页面上。
- **「建检查运行」使用 GitHub App 的 Checks 写权限**。细粒度个人令牌可用 **Commit statuses → Read and write** 回写提交状态。
- **触发工作流拿不到运行 ID**。GitHub 这个接口回空响应，只能隔几秒去查「工作流运行记录」。
- **ChatOps 一定要判 `is_bot`**，否则机器人会回复自己的评论，转起来几分钟就能把速率配额打光。
  顺便判一下 `author_association`（`OWNER`/`MEMBER`/`COLLABORATOR`），
  不判的话任何路人都能用斜杠命令指挥你的机器人。
- **看板要的是账号名，不是仓库名**。Projects V2 挂在用户或组织下。
  组织的看板要把「是组织」打开（留空的话插件会两种都试一次，多一次请求而已）。

## 限额

认证请求每小时 **5000 次**（GHES 由管理员配置）。凭证测试会回报当前余量。

被限流时插件会明确说是限流、还要等多久——**这与「权限不够」是两回事**，都是 403，
但前者等一会儿就好，后者要去改令牌权限。

短时间内大量写操作还会触发「二级速率限制」，这时插件会提示你在节点之间加等待。
