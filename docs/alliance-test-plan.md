# 联盟板块测试计划与验收用例

## 范围与执行规则

覆盖兑换区、让利区、私域商品、会员上架配额、托管订单、赠送报单、私聊历史、客服申诉与响应式界面。

资金、报单、并发与清理测试只在隔离测试数据库执行。HTTP 测试需要 ALLIANCE_API 与 ALLIANCE_TEST_CONFIG 显式指向同一测试环境。不要指向生产数据库。未执行的用例均为「待执行」，编译通过不代表实际交易验收通过。

## 已提供的自动化入口

| 入口 | 覆盖内容 |
| --- | --- |
| `cd web && npm run test:alliance` | Vue 模板、脚本、样式编译；表单验证；订单按钮权限；联系人商品会话汇总、历史去重排序；金额格式化 |
| `cd web` 后 `npx eslint --no-fix src/views/mobile/Alliance.vue src/components/AllianceChat.vue src/utils/allianceUi.mjs` | 本次前端文件静态检查 |
| `cd web` 后 `npm run build` | 项目生产构建 |
| `cd api` 后 `go test ./handler -run TestAlliance -count=1 -v` | 全部联盟业务逻辑：上架/配额/编辑/可见性、托管兑换、发单收单、快照、私聊、投诉、私域赠送报单（真实 handler + 真实事务） |
| `cd api` 后 `go test ./handler -run TestAllianceEscrowHTTP -v -count=1` | 显式配置隔离 MySQL 后，覆盖基本托管结算、越权、重复收单、让利、私域隔离、私聊访问权限；未配置则跳过 |
| `cd api` 后 `go test ./handler -run TestAllianceConcurrency -v -count=1` | 显式配置隔离 MySQL 后，真实并发验证：抢最后一个上架名额、余额只够一单、并发收单只结算一次、并发报单只扣一次；未配置则跳过 |

前端规则测试不是浏览器端到端测试。实际键盘、滚动、文件上传、视口与跨账号通讯仍需按下表执行。

## 测试数据

- 账号 A：普通会员，单笔在投 1000；B：VIP，4999；C：1 星，10000。
- 账号 D：2 星，50000；E：3 星，100000；F：无在投但有可用余额的买家。
- 买家算力余额分别准备：充足、恰好等于支付总额、少于总额、0。
- D/E 上架兑换商品：支付 8000、数量 700；让利商品：支付 8000、让利 2000。
- 测试商品名称含中文、英文、128 字边界、超长文本；图片包含正常、404、非图片、超过 8MB。
- 每个测试以数据库流水、用户余额、订单状态与页面反馈共同验证结果。

## 上架、编辑与可见性

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| L01 | P0 | A/B 尝试私域上架并绕过 UI 直接请求 | 无上架权限；数据库不新增 |
| L02 | P0 | C 连续上架 10 个私域商品，再添加第 11 个 | 前 10 个成功，第 11 个拒绝 |
| L03 | P0 | D 私域 20 个；兑换区 1 个；让利区 1 个 | 三个区域独立计数；分别超额拒绝 |
| L04 | P0 | E 私域 30 个；兑换区 3 个；让利区 3 个 | 三个区域独立限额 |
| L05 | P0 | 同一商家并发请求最后一个剩余名额 | 不能超额写入 |
| L06 | P1 | 名额已满后修改自己已有商品 | 能保存，不增加商品数量 |
| L07 | P0 | 其它账号提交商品 ID 修改名称/价格 | 拒绝，原记录不变 |
| L08 | P0 | 修改商品同时换区 | 拒绝换区 |
| L09 | P1 | 空名称、129 字、无效协议、非正数量、负数/非有限数值 | 前后端拒绝，无脏数据 |
| L10 | P1 | 编辑兑换比例后重新下单；查看已有订单 | 新单使用新比例；旧单支付与待释放快照不变 |
| L11 | P0 | F 获取全部商品和 zone=private 列表 | 看不到 D/E 私域商品 |
| L12 | P1 | 私域商品不填外链和电话，维护价格与封面 | 能保存，刷新后保留 |
| L13 | P1 | 图片上传成功、失败、超大、非图片 | 合法图片显示；失败给提示且不清空原资料 |
| L14 | P1 | 上传/保存中连点保存或关闭 | 不重复提交，交互状态清晰 |
| L15 | P1 | 数值在 9999/10000、49999/50000、99999/100000 两侧 | 配额准确，与头像等级对应 |

## 兑换与托管订单

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| E01 | P0 | 买家支付 8000 算力兑换 | 扣买家 8080，商家暂不到账；订单待发单 |
| E02 | P0 | 支付后直接由买家收单 | 拒绝，不放款 |
| E03 | P0 | 商家点已发单 | 变为待收单，商家余额仍不变 |
| E04 | P0 | 买家点已收单 | 商家加 8000，一次结算，订单完成 |
| E05 | P0 | 完成后重复/并发收单 | 不重复放款、不重复生成待释放、不重复手续费入池 |
| E06 | P0 | 非参与人确认订单或读取其它人的订单列表 | 拒绝操作；列表不泄漏 |
| E07 | P0 | 自买商品、伪造 zone、无效/下架商品 | 拒绝且余额不变 |
| E08 | P0 | 余额为 8080、8079.999999、0 | 恰好余额成功，其余拒绝；失败不建单 |
| E09 | P0 | 完成兑换区订单后检查积分和释放订单 | 不新增积分、不生成待释放 |
| E10 | P1 | 支付确认弹窗连续点击、取消后再下单 | 前端不重复提交；取消不扣款 |
| E11 | P1 | 刷新页面、切换买卖双方登录 | 订单持久化；按钮随角色、状态正确显示 |
| E12 | P1 | 支付/收单中网络失败 | 明确提示；刷新后以服务端状态为准，不能假报成功 |
| E13 | P1 | 全部、进行中、已完成筛选 | 仅展示当前区域相应状态 |

## 让利与释放

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| P01 | P0 | 支付 8000、让利 2000 的让利单 | 支付时仅托管，不立即产生释放订单 |
| P02 | P0 | 商家发单、买家收单 | 商家实际到账 8000；买家待释放 10000，商家待释放 2000 |
| P03 | P0 | 任一方没有额外在投订单 | 按当前需求仍生成约定待释放，不受旧再投开关限制 |
| P04 | P0 | 多次收单并检查流水 | 两份释放记录各只生成一次 |
| P05 | P0 | 运行一期静态释放任务 | 基数非零、释放不超剩余额度、余额与流水一致 |
| P06 | P0 | 检查释放补单对业绩与上架资格的影响 | 不计入业绩或上架资格 |
| P07 | P1 | 让利额 0、小数、很大值 | 合法值展示和计算一致；越界值拒绝 |
| P08 | P1 | 成交前后修改商家让利配置 | 已下单金额和释放快照不变 |

## 私域报单 / 赠送

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| G01 | P0 | 为有效客户赠送码报单 | 调用 confirmJihuoGift；扣赠送额及 1% 手续费，受益人为客户 |
| G02 | P0 | 错误密码、无效码、自赠、余额不足 | 失败无余额或订单变化 |
| G03 | P0 | 赠送额度低于门槛、达到复投上限、系统关闭激活 | 沿用原赠送接口约束 |
| G04 | P1 | 填写算力查看支出预览 | 展示赠送额、1% 服务费与合计 |
| G05 | P0 | 连点确认报单 | 单次请求进行中不能重复提交 |
| G06 | P1 | 成功后切换记录页并刷新 | 显示本人赠送记录；不展示其它用户记录 |
| G07 | P1 | 失败、取消、遮罩关闭后重新打开 | 失败保留可修改资料；关闭清空密码 |
| G08 | P1 | 检查记录语义 | 当前复用赠送流水，尚无商品 ID 关联；按赠送明细验收，不误当商品订单 |

## 私聊、历史与客服

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| I01 | P0 | 付款前买家从商品点私聊 | 可以发送；商家能在消息列表回复 |
| I02 | P0 | 双方重新进入聊天或刷新页面 | 服务端历史可见，消息顺序正确 |
| I03 | P0 | 同一联系人跨两个商品聊天 | 汇总双方各商品最近消息，无重复、无串号 |
| I04 | P0 | 第三人伪造 listingId/peerId | 无法读取或发送双方会话 |
| I05 | P0 | 账号切换、关闭后立刻打开另一联系人 | 旧请求不覆盖新会话，旧账号缓存被清理 |
| I06 | P1 | 空白、2000 字、2001 字、中文输入法回车、多行内容 | 合法消息保留格式；空白/过长拒绝；组合输入不误发 |
| I07 | P1 | 发送失败 | 草稿保留，有失败提示；不出现虚假的已发送 |
| I08 | P1 | 发送成功、下一次拉历史失败 | 已发消息仍可见；恢复后不重复 |
| I09 | P1 | 向上翻旧消息时对方发消息 | 不强制滚底部；显示新消息入口 |
| I10 | P1 | 某一个商品历史接口失败 | 其它商品历史仍显示；提示部分未同步并重试 |
| I11 | P1 | 退出会话再进入 | 同次页面使用中保留草稿；最新历史重新同步 |
| I12 | P1 | 消息超 200 条/商品 | 当前仅展示每商品最近 200 条；更早分页尚未实现，不按全量历史通过验收 |
| I13 | P1 | 搜索联系人或最近消息 | 精确说明是最近摘要搜索，不误称全文搜索 |
| I14 | P0 | 任一方从订单申诉 | 平台客服收到订单编号和描述，进入客服聊天 |
| I15 | P1 | 客服请求失败/离线 | 错误可见；离线留言按客服模块现有规则处理 |
| I16 | P0 | 商家在「自己上架的商品」点私聊 | 进入该商品的咨询列表，列出所有咨询过它的买家，人数即卡片角标 |
| I17 | P0 | 买家点私聊 | 直接进入与商家的单条会话，对端唯一，不出现会话列表 |
| I18 | P0 | 商家在兑换区 / 让利区同名入口 | 两区入口行为一致，都按「我是否是这件商品的所有者」判定 |
| I19 | P1 | 商家切到另一件商品点私聊 | 只显示该商品的咨询者，另一件商品的买家不串入 |
| I20 | P1 | 会话列表接口按 `listingId` 过滤 | 商家侧过滤后只剩该商品的咨询者；买家侧过滤后只剩卖家一条 |

## UI、响应式和可访问性

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| U01 | P1 | 320、375、430、768、1280 宽度检查三分区 | 无横向溢出；桌面双列、手机单列 |
| U02 | P1 | 长名称、超长订单号、小数大金额、图片 404 | 卡片不挤坏，文本可换行，操作仍可点击 |
| U03 | P1 | 编辑、报单、链接、支付确认、收单确认、聊天所有弹层 | 主次按钮一致；关闭、遮罩、滚动与安全区正常 |
| U04 | P1 | 手机键盘弹出、横屏、底部手势条 | 聊天输入可见，内容区可滚动，不遮挡发送 |
| U05 | P1 | 键盘 Tab 与 Enter、输入法组合输入 | 焦点清晰；按钮有可访问名称；不意外提交 |
| U06 | P1 | 首次加载、空数据、断网、接口 500、失败重试 | 各有明确状态；不能把加载失败伪装成无数据 |
| U07 | P1 | 进入任意联盟页面 | 无会员等级显示；会员展示仍在头像原位置 |

## 当前待验证的发布限制

- 后台争议仲裁、退款、取消托管订单未在本轮增加，不能把客服聊天等同于自动仲裁流程。
- 历史消息目前每商品最多 200 条，未实现更早历史分页、已读回执与消息撤回。
- 记录页当前最多读取 100 条赠送流水；公域商品和订单接口目前各最多 200 条，未实现全量分页。
- 私域赠送流水尚无商品维度关联，赠送成功不等于保存了独立商品订单。
- 4999 归 VIP、10000 归 1 星、50000 归 2 星、100000 归 3 星；该边界解释需要作为验收口径。

## 本轮执行记录

### 综合业务测试（`api/handler/alliance_suite_test.go`，真实 handler + 真实事务）

命令：`cd api && go test ./handler -run TestAlliance -count=1 -v`
结果：**24 个顶层用例、101 个子用例全部通过，0 失败，0 SKIP**，包耗时 164.33s。原始输出见 `docs/alliance-suite-live-result.txt`（仅本地 SQLite 的旧记录见 `docs/alliance-suite-result.txt`）。

统计口径提醒：部分用例的 `t.Log` 不带换行，`--- PASS` 会被拼接到日志行尾，直接 `grep "^--- PASS"` 只会数到 17 个。应按 `=== RUN   TestAlliance` 的唯一名称计数（24 个），`--- PASS` 出现在任意位置共 125 处（24 顶层 + 101 子用例）。

其中两个用例必须真实环境才能跑，均已设置 `ALLIANCE_API=http://127.0.0.1:5678`、`ALLIANCE_TEST_CONFIG=api/config.toml`：

- `TestAllianceEscrowHTTP`（85.91s）：真实 MySQL 事务 + 真实登录/鉴权链路，原始输出见 `docs/alliance-http-live-result.txt`。
- `TestAllianceConcurrency`（70.00s）：真实并发，详见下一节，原始输出见 `docs/alliance-concurrency-live-result.txt`。

`-run TestAlliance` 是前缀匹配，因此这一个命令同时覆盖上述两者；**未设置 `ALLIANCE_API` 时二者按跳过处理**，因此"绿灯"本身不能证明并发与托管链路已验证，必须确认环境变量已设置且没有 `SKIP`。

| 用例组 | 覆盖内容 |
| --- | --- |
| `TestAllianceRouteInventory` | 用路由清单固定"联盟没有下架/删除接口" |
| `TestAllianceDelistedListingIsInvisible` | 后台置 status=0 后列表隐藏且兑换被拒 |
| `TestAllianceListingCreateAndQuota` | 私域无外链上架、1 星无公域额度、普通会员无权限、公域按分区独立计数 |
| `TestAllianceListingQuotaBoundaries` | 9999/10000/49999/50000/99999/100000 六档边界 |
| `TestAllianceListingValidationMatrix` | 16 项输入校验 + 让利额归零/清零 + 私域忽略链接 |
| `TestAllianceListingEdit` | 改价、满额后仍可编辑、越权改、跨分区搬移、不存在 ID |
| `TestAllianceListingVisibility` | 私域隔离、作者可见、公域可见、私域不可兑换 |
| `TestAllianceExchangeEscrow` | 兑换区结算一次、让利区两份待释放、待释放不计上架资格、让利为 0 |
| `TestAllianceExchangeRejections` | 自买、分区伪造、商品不存在、未登录、余额不足/恰好/为 0、零比例 |
| `TestAllianceExchangeSnapshot` | 改价后旧单快照不变、新单用新价 |
| `TestAllianceDealStateMachine` | 越序收单、重复发单、订单不存在、私域单拒绝、seller-ack 已废弃、结算失败整体回滚 |
| `TestAllianceDealList` | 双方可见、非参与人不泄漏 |
| `TestAllianceChatMessaging` | 双向收发与顺序、2000/2001 字边界、空白拒绝、越权读、非所有者互聊拒绝、私域不可聊、自聊、未登录 |
| `TestAllianceChatConversationsAndLimit` | 会话按商品+联系人去重取最新、最近 200 条升序、空会话空数组 |
| `TestAllianceComplaint` | 投诉带订单号入库、空内容、2000/2001 字、图片 URL 校验、会话隔离 |
| `TestAlliancePrivateGift` | 赠送成功扣本金+1% 手续费并回流池、精确余额、差 1e-6 拒绝、小数算力、9 项拒绝分支、复投档位上限、复投次数、流水归属 |
| `TestAllianceEscrowHTTP` | 真实运行 API + 真实 MySQL：托管结算、越权、重复收单、让利、私域隔离、私聊访问权限 |

### 并发一致性（`api/handler/alliance_concurrency_test.go`，真实 API + 真实 MySQL）

命令：`cd api && go test ./handler -run TestAllianceConcurrency -count=1 -v`
结果：**1 个顶层用例、4 个并发场景全部通过**，耗时 67.69s。该用例也包含在 `docs/alliance-suite-live-result.txt` 的全套记录中，单独记录见 `docs/alliance-concurrency-live-result.txt`。

每个场景用 6 个同时起跑的请求，且各自使用独立账号，避免余额/配额互相污染。

| 场景 | 断言 | 结果 |
| --- | --- | --- |
| 上架名额只允许一个请求抢到 | 2 星 1 个公域名额下并发 6 次上架，恰好 1 次成功，库内恰好 1 条 `status=1` | 通过（靠 `chatgpt_users` 行锁 + 事务内计数） |
| 余额只够一单时不能超发 | 余额 8080 并发 6 次兑换，恰好 1 次成功，余额归 0，订单恰好 1 条 | 通过（`WHERE power >= ?` 条件更新） |
| 并发收单只结算一次 | 商家到账恰好 8000、待释放恰好新增 2 份、回流池恰好新增 80 | 通过（订单行锁 + `status=done` 幂等返回） |
| 并发报单只扣一次 | 余额 2020 并发 6 次赠送 2000，恰好 1 次成功，收款人新增 1 条订单，回流池新增 20 | 通过（条件更新 + 事务） |

幂等语义记录：并发收单时，后来者返回 `订单已完成` 且 `code=0`，因此该场景只按副作用断言，不按“成功次数=1”断言。

测试数据在 `t.Cleanup` 中按 `user_id`/`owner_id` 级联硬删，清理失败会显式报错而不是静默吞掉（这是共享真实库）。

### 待释放单的释放链路（已核实，修正此前误判）

此前记录称「XXL-Job 没有处理 `alliance_topup` 的任务，释放链路无落点」，这个结论**是错的**：当时只查了 XXL-Job 注册表，漏了 URL 触发的接口。

实际释放入口是现成的：

```
GET /api/mintOrder/jsSl?key=2215be7e811d77a5
```

- 处理器：`MintOrderHandler.CalcSuanli`（`api/handler/mint_order_handler.go`），路由注册在 `main.go` 的 `/api/mintOrder/` 组。
- 选取条件：`chatgpt_users.status = 1` AND `TIMESTAMPDIFF(MINUTE, od.created_at, NOW()) > OrderPayTimeout` AND `od.status = 8`。
- **不区分 `pay_way`**，而 `grantPendingOrder` 写入的待释放单正是 `status = 8 (OrderZyz)`，因此联盟让利待释放单本来就在这个链路里，无需新增任务或接口。

释放规则（与普通订单完全一致，直接复用）：`daily = sales × StaticReleaseRateByDays(存续天数)`，受 `power - js_power` 与 `now_power` 双重封顶；写 `PowerLog(model='静态收益释放')`，随后触发现有推荐奖/间推/管理奖静态释放。

重复调用安全：同一订单当天已存在 `model='静态收益释放'` 流水时跳过，因此宝塔计划任务每日触发一次即可，多触发不会重复释放。

真实库佐证（只读查询，未写入）：

- `pay_way='alliance_topup'` 共 27 条，全部 `status=8`、`js_power=0`、`now_power=power` —— **至今一次都没释放过**，说明该 URL 尚未被调度。
- 当前配置 `zj_plus=0.005`（0–10 天段），`sales=10000` 的单每日应释放 50，比例非零，不存在「全落到 skippedZero」的情况。
- 这批历史单的 `order_no` 形如 `PV...M`、`subject='私域让利商家补待释放…（不计业绩）'`，不是当前 `alliance_handler.go` 生成的 `AX<id>C/M` 形态，来自更早的实现版本。

### 私域商品字段语义（已确认，非缺陷）

`AllianceListing.PayPower` 的 `gorm:"default:10000"` 对私域商品**没有业务影响**，确认依据：

- 前端私域卡片不渲染兑换面板（`v-if="active !== 'private'"`），只显示 `price`，`payPower` 不出现在界面上。
- `Exchange` 只接受 `exchange` / `profit`，私域商品不可能生成 `AllianceDeal`，因此 `payPower` 不会被任何结算路径读取。
- `chatScope` 对 `zone='private'` 直接拒绝，私域商品也不能发起私聊。
- 私域商品的唯一动作是「为客户报单」，走 `POST /api/payment/confirmJihuoGift`，入参只有 `code` / `power` / `password`，与 listing 无关联。

仍成立的真实问题（与私域无关，影响公域）：同一 `CheckReinvestTierLimit` 只按 `user_id + sales 区间` 计数，不排除 `pay_way`，联盟让利待释放单会占用复投档位次数。

### 本轮确认的实现问题（测试已固定，未改动业务代码）

- 联盟让利生成的待释放单会被 `CheckReinvestTierLimit` 按 `sales` 所在档位计入复投次数，档位满额后真实报单会被拒。`credit_max_policy.go`、上架资格查询（`maxInvestAndReinvest`）、后台统计均已排除 `alliance_topup`，只有复投档位校验漏了。
- 推荐奖静态释放的来源查询 `WHERE user_id = ? AND status = 8 AND now_power > 0` 同样不排除 `alliance_topup`，上级的联盟待释放额度会被优先用作奖励释放来源。
- 私聊权限语义：任何用户都能向商品所有者发起会话（`chatScope` 只校验"自己是 owner 或对方是 owner"），但读取按双方成对过滤，读不到他人对话；`other → buyer` 这种谁都不是 owner 的组合会被拒绝。

### UI 与构建

- 前端规则与 Vue 编译：8 组测试全部通过（`npm run test:alliance`，`web/tests/alliance/ui.test.cjs`）。
- 联盟页面、聊天组件与共享规则 ESLint：`src/views/mobile/Alliance.vue`、`src/components/AllianceChat.vue`、`src/utils/allianceUi.mjs`、`src/utils/allianceApi.js` 全部通过（exit 0），仅有 caniuse-lite 数据陈旧的无关告警。
- 项目生产构建：`npm run build` exit 0，dist 重建于 2026-12-02 13:19。
- 浏览器回归 `python tests/alliance/browser.py`：dist 已与源码同步，17 个场景全部 PASS（layout / publish_edit / publish_failure / payment / payment_failure / seller_ships / gift / load_recovery / upload / history / chat_failure / partial_history / search / appeal / no_permission / offline_listing / broken_cover）。
- 浏览器请求全部模拟，不执行真实支付、赠送、放款或数据库写入；因此它只能证明前端渲染与交互分支，不能证明真实后端联通。
- `go vet ./...` 有 4 处告警，全部位于本次未改动的文件，属既有问题，与联盟改动无关：
  - `utils/permission.go:17` unreachable code
  - `service/payment/payjs_service.go:122` 使用 resp 前未检查 err
  - `handler/chatimpl/chat_handler.go:203` `%d` 格式符收到 float64
  - `handler/admin/order_handler.go:673` `%f` 格式符收到 string
  - 联盟相关文件（`alliance_handler.go`、`alliance.go`、5 个测试文件）无任何 vet 告警。

### 前后端契约核对

- `web/src/utils/allianceApi.js` 的 11 个 HTTP 调用全部落在 `main.go` 的 `/api/alliance/` 10 条路由上（`GET private-deals` 通过 `action` 复用 3 次：订单列表 / 会话列表 / 历史消息），无孤儿调用。`POST private-deals/seller-ack` 前端已不再调用，后端保留为显式废弃提示。
- 报单记录页调用 `/api/powerLog/list`，`model` 传 `'赠送激活:'`；后端 `ConfirmJihuoGift` 写入 `Model = "赠送激活:受益人(<username>)"`，`PowerLogHandler.List` 使用 `LIKE %...%` 匹配。已核对冒号均为 U+003A（半角），前后端一致，不会出现"报单成功但记录页为空"。
- `AllianceMessage` 未出现在 `main.go` 的 AutoMigrate 列表中，但由 `NewAllianceHandler` 内部 AutoMigrate，建表不会遗漏。

### 仍未验证

- 静态释放的实跑：`GET /api/mintOrder/jsSl` 会遍历全库 `status=8` 订单并对真实用户放款，属生产写操作，本次只在真实库做只读核对（27 条待释放单均 `js_power=0`），未实际触发。
- 下架已具备（`POST /api/alliance/listings/offline`、`/online`，见下文「本轮新增能力」）；删除接口仍未提供。
- 前端与真实后端联调：浏览器回归全部为 mock 响应，真实跨账号聊天、真实上传、真实支付弹窗未在浏览器里跑过。
- 响应式与可访问性刻度：320/375/430/768/1280 多宽度、横屏、软键盘顶起、Tab 焦点顺序（U01/U04/U05）未逐项量化验收；`browser.py` 的 `layout` 只覆盖单一视口。
- 并发强度：并发用例固定 6 个同时请求、单进程发起，未做 `-race` 检测，也未验证更大压力下的行锁等待超时行为。
- 图片上传边界：8MB 上限、非图片文件、上传中途关闭（L13/L14）在浏览器测试里是 mock，未打真实上传接口。

---

## 本轮新增能力：下架 / 后台联盟管理 / 移动端排版

### 1. 下架与重新上架（用户侧）

| 方法 | 路径 | 语义 |
| --- | --- | --- |
| POST | `/api/alliance/listings/offline` | `status: 1 → 0`，停止新兑换 |
| POST | `/api/alliance/listings/online` | `status: 0 → 1`，重新占用本区名额 |

写入路径 `setListingStatus` 的规则（真实事务，SQLite 与 MySQL 同构）：

- 只有 `owner_id` 本人可改；他人调用返回「只能操作自己上架的商品」，且状态不变。
- 重复下架幂等（已是目标状态时直接返回，不报错）。
- 重新上架必须重新核销区块名额：先离线再新建同类商品占位后，原商品上架会返回「名额已满」。
- 进行中的托管订单不因下架中断：下架返回 `pendingDeals` 笔数，商家仍可发单、买家仍可收单、结算照常（用例已跑完整链路）。

读路径同步调整：`GET /api/alliance/listings` 由「只返回 status=1」改为「在售公域 + 自己名下全部」，否则商家下架后无法在页面里重新上架；他人可见范围不变（私域仍然只有作者可见）。

### 2. 后台联盟管理（管理端）

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| POST | `/api/admin/alliance/listings` | 商品列表（分区 / 状态 / 关键词 / 商家ID / 分页 + 在售/已下架统计） |
| POST | `/api/admin/alliance/listing/setStatus` | 强制下架 / 恢复上架 |
| POST | `/api/admin/alliance/deals` | 托管订单列表（分区 / 状态 / 关键词 / 分页 + 托管算力与服务费汇总） |

模块边界：后台刻意**不做任何资金动作**（不发放、不扣减、不改金额），结算只存在于 `handler.AllianceHandler` 的托管事务里，避免出现第二条资金来源。后台的写操作只有状态位，且不受上架名额限制（用于违规/误挂处置）。

字段映射复用 `handler.AllianceListingVO` / `handler.AllianceDealVO`，两端不会各写一套。

前端页面：`web/src/views/admin/AllianceAdmin.vue`（路由 `/admin/alliance`，侧栏「联盟管理」），分「联盟商品 / 托管订单」两个标签页。

### 3. 移动端排版收紧

`web/src/views/mobile/Alliance.vue` 只改密度，未改结构与类名（浏览器回归依赖这些选择器）：

- 卡片 padding 20→13px、圆角 18→14、封面 62→46px、按钮高度 42→36px。
- 兑换面板由 17px 上下留白 + 23px 数字改为 9px + 18px；让利面板、私域价格区同步收紧。
- 顶部导航与标签栏留白压缩，底部安全区 100→76px；`section-heading` 描述文字单行省略。
- 实测（headless Chrome，390×844）：兑换区单卡 230px，3 个商家整页 scrollHeight 1012px，首屏可见 2 张完整卡片 + 第 3 张开头。

### 4. 本轮执行记录

| 项 | 命令 | 结果 |
| --- | --- | --- |
| 后端编译 | `go build ./...` | exit 0 |
| 联盟主套件 | `go test ./handler -run TestAlliance -count=1 -vet=off` | ok 170.99s |
| 后台联盟单测 | `go test ./handler/admin -run TestAdminAlliance -vet=off` | ok |
| 前端规则 | `npm run test:alliance` | 8/8 pass |
| ESLint | 4 个改动文件 | exit 0 |
| 生产构建 | `npm run build` | exit 0 |
| 浏览器回归 | `python tests/alliance/browser.py` | 17/17 PASS |

新增用例：`TestAllianceListingOffline`（5 个子用例）、`TestAdminAllianceListingList`（6 个子用例）、`TestAdminAllianceSetListingStatus`（4 个子用例）、`TestAdminAllianceDealList`、浏览器 `offline_listing`。

测试中固定的既有缺陷（仍未改业务代码）：`AllianceListing.Status` 与 `PayPower` 同属 `gorm:"default:..."` 家族，`Create` 传 0 会被默认值顶成 1/10000，因此「以 0 状态创建下架商品」只能靠 `UpdateColumn` 落库——后台测试里已注明。

### 5. 仍未验证（本轮新增部分）

- 后台三个接口没有对真实 MySQL 跑过，只在 SQLite 上验证了筛选、分页、统计与状态位；生产库上的分页排序（`id DESC`）与 `SUM(status = 1)` 依赖 MySQL 方言，尚未实测。
- 后台没有操作审计日志：`api` 里没有 admin 操作日志表，强制下架谁操作的无法追溯。
- 真实用户端与后台的联调未做：浏览器回归仍是 mock 响应。

---

## 私聊入口的角色语义（本轮新增）

同一个「私聊」按钮，对商家和买家是两种形态；判定依据只有一条：**我是不是这件商品的所有者**。兑换区、让利区共用同一套判定，私域区不上出现咨询入口（商品只有作者可见，没有咨询者）。

```mermaid
flowchart TD
  A[商品卡片点击私聊] --> B{mine item<br/>ownerId == me}
  B -- 是：商家 --> C[openInquiries listingId=商品, peerId 空]
  B -- 否：买家 --> D[openChat listingId=商品, peerId=ownerId]
  C --> E[AllianceChat inbox 模式<br/>GET conversations?listingId=商品]
  E --> F[按人聚合，每人一行<br/>显示 peerName + 最近一条]
  F --> G[点某人 → 打开该 (商品,买家) 会话]
  D --> H[直接打开单条会话<br/>对端唯一 = 商家]
```

| 层 | 职责 | 位置 |
| --- | --- | --- |
| 后端 | 会话键 `(listing_id, peer)`，`listingId` 可选过滤，附带 `peerName` | `handler.AllianceHandler.conversations` |
| 纯函数 | `listingPartners(threads, listingId)`：先按商品过滤，再按人去重（服务端已按 id 倒序，保留最近一条） | `web/src/utils/allianceUi.mjs` |
| 组件 | inbox 态（列表 + 搜索 + 商品 scope 条）与会话态切换，`back` 在会话态回到列表 | `web/src/components/AllianceChat.vue` |
| 页面 | 三个入口：卡片私聊（按角色分派）、顶部「消息」、订单「联系对方」 | `web/src/views/mobile/Alliance.vue` |

刻意保留的差异：订单里的「联系对方」永远是单条会话，因为一笔订单的对端是确定的，与商品归属无关。

### 本轮执行记录（聊天语义）

| 项 | 命令 | 结果 |
| --- | --- | --- |
| 后端编译 | `go build ./...` | exit 0 |
| 联盟主套件 | `go test ./handler -run TestAlliance -count=1 -v -vet=off`（真实 API） | 26 顶层 / 112 子用例，FAIL 0、SKIP 0，187.89s |
| 前端规则 | `npm run test:alliance` | 9/9 pass |
| 生产构建 | `npm run build` | exit 0 |
| 浏览器回归 | `python tests/alliance/browser.py` | 19/19 PASS（新增 `buyer_chat_entry`、`seller_inbox`） |

新增/更新用例：`TestAllianceChatConversationsByListing`（商家按商品看到多个咨询者并带 `peerName`、商家另一件商品只有自己的咨询者、买家按商品过滤只剩卖家）、`ui.test.cjs` 的 `listing partners are scoped to one listing and deduplicated by person`、浏览器 `buyer_chat_entry` / `seller_inbox`。mock 端同步改成用 `senderId/receiverId` 推导对端，避免用单一 `peerId` 掩盖角色差异。

---

## 兑换区 / 让利区：C2C 报价与限额（本轮新增）

公域两个区不再卖「固定价的一单」，改成币安 C2C 那种报价卡：商家给出**比例**和**单笔限额**，买家在区间内自己输入支付算力，系统自动折算积分与应付。

### 口径（已确认）

| 项 | 口径 | 位置 |
| --- | --- | --- |
| 比例 | `ratio = productAmount / payPower`，商家填「123 支付算力 ↔ 5 积分」就是这套基准 | `allianceRatio` / `exchangeRatio` |
| 限额 | 单笔支付算力区间 `[minPower, maxPower]`，含两端；`min=0` 视为未设置 | `min_power` / `max_power` 列 |
| 积分 | `round2(power × ratio)`，两位小数 | `allianceRound` / `exchangeQuote` |
| 服务费 | 支付算力 × 1%，不取整（与结算口径一致） | 同上 |
| 让利额 | **固定值**，不随本单兑换量放大：买家待释放 ×5、商家 ×1 | `TestAllianceProfitIsFixedPerDeal` |
| 老商品 | 加列前上架的公域商品 `min/max=0`，列表里对买家隐藏，商家必须重设区间才能重新上架 | `allianceLimitReady` |

```mermaid
flowchart LR
  A[商家表单<br/>支付算力 + 兑换积分] --> B[实时比例预览<br/>1 算力 = x 积分]
  B --> C[填最低 / 最高限额]
  C --> D{min>0 且 max>=min}
  D -- 否 --> E[前端拦截 + 后端 400 文案]
  D -- 是 --> F[上架, VO 带 ratio/limitReady]
  F --> G[买家看到报价卡<br/>比例 + 限额]
  G --> H[点立即兑换 → 弹层输入算力]
  H --> I{min ≤ 输入 ≤ max}
  I -- 否 --> J[就地报错 + 禁用确认]
  I -- 是 --> K[应付 = 输入 + 1% 服务费<br/>可得积分 = 输入 × ratio]
```

### 数据流与职责

| 层 | 职责 | 位置 |
| --- | --- | --- |
| 存储 | `min_power` / `max_power` 两列；`pay_power`/`product_amount` 语义改为比例基准 | `store/model/alliance.go` |
| 后端校验 | 公域上架/编辑/重新上架统一走 `allianceLimitReady`；下单走 `allianceCheckPower` | `handler/alliance_handler.go` |
| 后端 VO | 下发 `minPower` / `maxPower` / `ratio` / `limitReady`，前端不自己判断「能不能兑」 | `AllianceListingVO` |
| 纯函数 | `exchangeRatio` / `exchangeLimit` / `exchangeQuote` / `listingError` 限额分支 | `web/src/utils/allianceUi.mjs` |
| 页面 | 报价卡、兑换弹层（居中）、商家表单比例预览、封面点击外跳 | `web/src/views/mobile/Alliance.vue` |

接口契约变化（破坏性）：

- `POST /api/alliance/exchange`：新增必填 `power`（本单支付算力）；不再接受「按上架固定价成交」。
- `POST /api/alliance/listings`：公域两个区新增必填 `minPower` / `maxPower`，`minPower<=0` 或 `maxPower<minPower` 直接拒绝。

### 用例

| ID | 级别 | 操作 | 预期 |
| --- | --- | --- | --- |
| C01 | P0 | 兑换区上架时不填限额 / min=0 / max<min | 拒绝，文案指向限额 |
| C02 | P0 | 买家输入 = 最小值、= 最大值 | 均可成交，积分按比例折算 |
| C03 | P0 | 买家输入低于最小值 / 高于最大值 | 拒绝并带具体数字；弹层内直接禁用确认 |
| C04 | P0 | 弹层内连续改输入 | 应付、服务费、可得积分即时刷新，不产生请求 |
| C05 | P0 | 不传 `power` | 「请输入有效的兑换算力」，不建单 |
| C06 | P0 | 老商品（min=max=0）兑换 | 「商家尚未设置兑换限额」，列表对买家不可见 |
| C07 | P0 | 让利区同一商品小额单 vs 大额单 | 待释放完全一致（固定让利），积分随比例变化 |
| C08 | P1 | 点商品封面 | 直接打开商家平台链接（新标签）；私域退化为看大图 |
| C09 | P1 | 商家填 123 支付算力 / 5 积分 | 表单实时显示「1 算力 = 0.04065 积分」，提交体与库一致 |
| C10 | P1 | 下架后重新上架 | 重新占用名额；未设区间时先要求补限额 |

### 本轮执行记录（C2C 报价）

| 项 | 命令 | 结果 |
| --- | --- | --- |
| 后端编译 | `go build ./...` | exit 0 |
| 联盟主套件 | `go test ./handler ./handler/admin -run "TestAlliance\|TestAdminAlliance" -count=1 -vet=off` | ok（handler 10.49s、admin 0.24s） |
| 前端规则 | `npm run test:alliance` | 12/12 pass |
| 静态检查 | `npx eslint …Alliance.vue allianceUi.mjs allianceApi.js ui.test.cjs` | exit 0 |
| 生产构建 | `npm run build` | exit 0 |
| 浏览器回归 | `python tests/alliance/browser.py` | 23/23 PASS（新增 `merchant_rates`、`quote_limits`、`cover_link`） |

新增/更新用例：`TestAllianceExchangeLimits`（区间内折算、越界、边界值、不传算力、余额不足、老商品）、`TestAllianceProfitIsFixedPerDeal`、`TestAllianceListingValidationMatrix` 的「缺最低限额 / 最高低于最低」、`ui.test.cjs` 的限额分支断言，以及浏览器三个新场景。所有 GO 夹具（内存版、SQLite 套件、真实 HTTP、并发）已补齐 `minPower/maxPower` 与 `power`，否则会以「未设置限额」提前失败。

## 国际化（i18n）口径与执行记录

### 键空间划分

| 命名空间 | 覆盖页面 | 键数 |
| --- | --- | --- |
| `alliance.*` | `/mobile/alliance`、`AllianceChat.vue` | 179 |
| `allianceAdmin.*` | `/admin/alliance` | 77 |

两套键必须在四个语言包中是完全对齐的同一棵树，任何新增文案都同步补齐 `zh-CN / en-US / ja-JP / kr-KR`。

### 判定规则

- 模板、toast、`showConfirmDialog`、`ElMessage`、`ElMessageBox` 文案一律走 `t()`；`allianceUi.mjs` 只返回语义错误码（`{ code, field }`），翻译留给组件。
- 分区、状态、筛选器这类「文案数组」必须写成 `computed`：常量数组会把首帧语言冻结，切语言后不跟随。
- 组件库语言跟随 `i18n.global.locale`：`App.vue` 的 `el-config-provider` 与 Vant `Locale` 已绑定，所以 dialog 按钮（取消/确定）不是中文残留源。
- 后端下发的 `model` 过滤值（如 `'赠送激活:'`）属于数据协议，不翻译。
- 中文字符只允许出现在注释里。`ui.test.cjs` 用正则剔除注释后扫中文，残留即失败。

### 本次修复

| 问题 | 根因 | 修法 |
| --- | --- | --- |
| 后台 `/admin/alliance` 整页中文 | 该页从未接入 i18n（89 处硬编码、0 处 `t()`） | 新增 `allianceAdmin` 命名空间（4 语言 × 77 键），表头/筛选/确认框/提示全部词条化，`zones`、`dealStatuses` 改 `computed` |
| 上架确认框标题错位 | `confirmOnlineTitle` 键不存在，代码用 `t('alliance.online')` 顶替，标题与按钮都显示「重新上架」 | 补 `confirmOnlineTitle`（确认上架 / Relist offer / 再掲載の確認 / 다시 올리기 확인），标题与确认按钮分属两个词条 |

### 执行记录

| 项 | 命令 | 结果 |
| --- | --- | --- |
| 词条对齐 | `node` 校验四语言 `allianceAdmin` 键树 | 77 × 4，missing/extra 均为空；英文包无 CJK |
| 前端规则 | `node --test tests/alliance/ui.test.cjs` | 16/16 pass（新增「后台联盟页四语言齐全」护栏） |
| 生产构建 | `npm run build` | exit 0 |
| 浏览器回归 | `python tests/alliance/browser.py` | 24/24 PASS（含 `english_ui`：英文界面零中文残留、Vant dialog 按钮随 locale 切换） |

浏览器脚本两处稳健性修正：`goto` 首屏放宽到 45s（每个用例新 context、无缓存，冷启动偶发超过 10s）；私聊按钮改按 `.chat-entry` 断言文本前缀（未读角标会拼进 accessible name，变成 `Chat 1`）。


