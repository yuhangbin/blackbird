# 内置 CN 分流名单

这两份文件是 [MetaCubeX/meta-rules-dat](https://github.com/MetaCubeX/meta-rules-dat) 的 MRS v1 原始数据，于 2026-12-12 下载。来源为 [2026-12-11 的 meta 分支快照](https://github.com/MetaCubeX/meta-rules-dat/tree/8600f4938937951c63ab77764e067cc0254ba858/geo)，仅修改本地文件名。上游的 GPL v3 许可文本随附于 [LICENSE](LICENSE)。构建方式和原始数据来源见 [上游生成脚本](https://github.com/MetaCubeX/meta-rules-dat/blob/master/.github/workflows/run.yml)。

| 文件 | 上游文件 | 条目 | SHA-256 |
| --- | --- | ---: | --- |
| `geosite.mrs` | [国内域名](https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/8600f4938937951c63ab77764e067cc0254ba858/geo/geosite/cn.mrs) | 110177 | `0b8c7c4d9773471991dd65737fdb16f3bf1baf2512c8b764d4c235318f01b7c6` |
| `geoip.mrs` | [国内 IP](https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/8600f4938937951c63ab77764e067cc0254ba858/geo/geoip/cn.mrs) | 5424 | `f4c2b73e2dc0b278aec117fa6a40047d5a3816b6d5e7d63e7ebcfa6a501fcb27` |

在线更新从 [GitHub](https://github.com/MetaCubeX/meta-rules-dat/tree/meta/geo) 或 jsDelivr 读取上述路径的最新版本，仅写入用户缓存。读取时检查压缩流、数据类型和长度、域名树结构、IP 区间顺序及代表性地址。缓存中的 SHA-256 用于发现本地数据损坏。两条下载渠道对应同一上游，规则分类仍取决于上游维护。

二进制布局参考 Mihomo 的 [MRS 文件头](https://github.com/MetaCubeX/mihomo/blob/0455d0d28c4526937380505153e65a843d8612e8/rules/provider/mrs_reader.go)、[域名树](https://github.com/MetaCubeX/mihomo/blob/0455d0d28c4526937380505153e65a843d8612e8/component/trie/domain_set_bin.go)和 [IP 区间](https://github.com/MetaCubeX/mihomo/blob/0455d0d28c4526937380505153e65a843d8612e8/component/cidr/ipcidr_set_bin.go)。
