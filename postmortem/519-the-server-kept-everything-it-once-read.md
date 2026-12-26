# 519: 桌面版的后台服务把读过一次的东西一直留在内存里

日期：2026-12-25 · 平台：桌面（macOS / Windows / Linux）、alma-server · 版本：0.4.3055

## 现象

桌面版的后台服务在一台天天用的 Mac 上占 190–240 MB，每 30 秒上下摆动一次 50 MB。空跑的服务、没有对话在进行，也要五六十 MB。

## 根因

几件互不相干的事加在一起，共同点是**缓存只管「过期后不再用」，没人管「过期后拿掉」**：

1. **模型目录**：一万五千多个模型的能力表，每个一个 Go 对象加一段 JSON，另有一份用来做子串匹配的 AC 自动机，共 14.9 MB。每次刷新整张表重写一遍数据库，哪怕一行都没变。
2. **文件树**：@ 选文件用的整棵树，10 秒后就不再拿来回答，但条目还在 map 里。一万九千个文件的仓库是 9.2 MB，开过几个工作区就有几份。
3. **对话全文检索**：为 256 个对话各存了三份文字（原文、折叠大小写后的逐条、再拼成一整串），共 68.5 MB，搜过一次就留到退出。
4. **中文分词词典**：8.4 MB，切过一次词就留到退出。
5. **后台任务名索引**：从一行日志里取出任务名，取的是子串，Go 的子串指着整行。500 个任务、每行 200 KB，名字几 KB，钉住 106.6 MB。
6. **占满所有核**：Go 默认每个核一份分配缓存、对象池和回收工人。18 核的 Mac 上，55 MB 里有 15 MB 是这个，而服务几乎从来用不满两个核。
7. **垃圾攒得跟活数据一样多**：GOGC=100 的意思是活数据 100 MB 就再攒 100 MB 垃圾，跟分配快慢无关。之前为了压住它，每 30 秒强制回收两遍，约占服务自身 CPU 的三分之一。

## 修复

- `modelcaps/pack.go`：目录压成一整块字节加哈希表，模型名和能力 JSON 都是其中一段；子串匹配改成在哈希表里查各个前缀长度。下载带 ETag，内容没变就不解析；变了也只写有差别的行。
- `workspaces/treecache.go`、`refs/g324_threadsearch.go`：到期就从 map 里删掉，目录有改动时当场删掉。定时器只记键和时间，不拿着条目本身。
- `herdr/content_search.go`：只存原文和拼好的一整串，逐条的是它的切片；5 分钟没人搜就全放掉。
- `jieba`：5 分钟没人切词就放掉词典，下次用时再读（80 毫秒左右）。
- `herdrtranscript/background.go`：任务名 `strings.Clone`，不再拿着整行。
- `gctune/procs.go`：默认最多用 4 个核。本地向量模型这类真能摊到多核上的活，用 `gctune.Wide()` 临时放开。环境里写了 `GOMAXPROCS` 就听它的，4 核及以下的机器不动。
- `gctune/gctune.go`：攒多少垃圾按分配速度算，让回收大约占一个核的 0.4%：分配慢就少攒，分配快才放宽到原来的上限。忙时的强制回收只在多占了 64 MB 以上时做一遍。

## 效果

各处单独量（Apple 芯片 Mac）：

| 留在内存里的 | 之前 | 之后 |
| --- | --- | --- |
| 模型目录（15,308 个模型） | 14.9 MB | 2.1 MB |
| 对话检索的文字（256 个对话） | 68.5 MB，一直留着 | 40.7 MB，闲 5 分钟后为 0 |
| 一棵一万九千个文件的树 | 9.2 MB，一直留着 | 10 秒后为 0 |
| 中文分词词典 | 8.4 MB，一直留着 | 闲 5 分钟后为 0 |
| 500 个后台任务的名字（每行 200 KB） | 106.6 MB | 0.12 MB |

整台服务，同一份数据（8,443 个对话、2.98 万条消息、540 MB 的库、1.5 万个模型），新旧两版同时跑、互换数据目录，4 轮取中位数，18 核 Mac：

| | 之前 | 之后 |
| --- | --- | --- |
| 启动 10 秒后的内存 | 38 MB | 31.5 MB |
| 每秒 8 个请求、连续 20 秒：内存平均 | 116 MB | 120 MB |
| 同上：CPU（占一个核） | 9.3% | 8.6% |
| 停下 12 秒后的内存 | 57.5 MB | **36 MB** |
| 活数据 | 14.3 MB | 11.0 MB |
| 请求耗时中位数 | 0.7 ms | 0.7 ms |
| 8 个大查询同时来，最慢的一个 | 40.5 ms | 42.5 ms |
| 从启动到能回答 | 475 ms | 444 ms |

请求密集时内存没有降：活数据只有十几 MB，攒到 96 MB 再回收更省 CPU，这是原来就有的取舍。活数据大的时候差别才出来。用合成的分配负载单量回收节奏（66 秒，含 4 核上限，内存为平均值）：

| 活数据、分配速度 | 之前 | 之后 | CPU 之前 → 之后 |
| --- | --- | --- | --- |
| 100 MB、每秒 1.5 MB | 128 MB | 130 MB | 0.63% → 0.59% |
| 300 MB、每秒 1.5 MB | 320 MB | 306 MB | 0.90% → 0.72% |
| 20 MB、每秒 20 MB | 186 MB | 108 MB | 2.56% → 2.46% |
| 100 MB、每秒 40 MB | 389 MB（最高 435） | 171 MB（最高 174） | 6.81% → 6.61% |

天天用的那台 Mac 上的 190–240 MB 会降到多少，要等它换上这一版才量得到，这里不推算。

## 试过、没有采用

- 限 2 个核：只比 4 个核再少 1 MB，多个大查询同时来时就没有余地了。
- 6 个核：45 MB，比 4 个核多 5 MB。

## 验证

- `modelcaps`：`TestPackLongestIn`（随机数据与旧算法逐一对照）、`TestPackHoldsEveryEntry`、`TestPackJSONKeepsUndefined`、`TestRefreshUnchanged`、`TestRefreshFailureKeepsTheCatalog`。
- `TestTreeCacheDropsOldTrees`、`TestChatTextIndexDrops`、`TestCutAfterDrop`、`TestIndexJobResultHoldsNoLine`。
- `gctune`：`TestHeadroom`、`TestPaceFollowsTheRate`、`TestWide`。
- `server-go` 全部包在 macOS 上跑过，`internal/herdr` 分 4 片、`internal/server` 分 3 片；失败的 `TestDarwinTreeFewDescriptors`、`TestBundledSkillsHaveLocalizedDescriptions`、`TestG298WindowsEnvironment`、`TestG292Resolve`、`TestG292WinShellFact`、`TestG342RouteWords`、`TestUICompactionMatchesNode` 在没有这次改动的代码上同样失败；`TestCoreSourceGolden`、`TestPiSlashBracketedPasteAndPickerClose` 是早就记下的旧失败；`TestNativeProcessesAsPs` 在机器忙时失败过一次，单独跑新旧两版都通过。macOS、Linux、Windows 三个目标都能编译。

## 教训

- 缓存要有两条规则：什么时候不再用它，什么时候把它拿掉。只写了第一条，内存就只涨不落。
- 从大字符串里取一小段长期保存，要 `strings.Clone`。
- `phys_footprint` 不含 Go 已经还给系统的页，所以看到的 200 MB 是真的在用，不是「Go 占着没还」。
- 核数在 Go 里也是内存：每个核一份缓存。

## 相关

- `postmortem/510-idle-chats-never-went-to-sleep.md`、`postmortem/481`、`postmortem/482`（同一个服务的 CPU）
