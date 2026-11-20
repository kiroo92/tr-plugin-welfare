Subscription spending is excluded from welfare check-in thresholds and earned lottery chances. Mixed requests count only the amount paid from the wallet.

## Upgrade notes

Upgrade `kiroo92/TokenRouter-plugin-data` to **v0.7.6 or later** before installing Welfare Center 0.1.8. The host supplies the wallet-funded `balance_cost` usage field; the plugin rejects consumption reward settlement when that field is unavailable.

The plugin retains the SQLite storage, DataDir requirement, monetary precision, and recovery behavior from v0.1.7. When upgrading from a version before the SQLite migration, follow the backup and migration instructions in the README.

## Bug fixes

- Check-in eligibility uses wallet spending and excludes subscription allocations.
- Earned lottery chances use the same wallet-only amount, including the wallet portion of mixed billing.
- Repeated refreshes and SQLite reopen retain previously granted chances without awarding the same spending twice.

## Installation

Update through the existing signed source, or upload the archive for your operating system and architecture. The signing public key and source URL remain the same.

- [Installation and backup instructions](https://github.com/kiroo92/tr-plugin-welfare/releases/download/v0.1.8/README.md)
- [Required host release](https://github.com/kiroo92/TokenRouter-plugin-data/releases/tag/v0.7.6)

<details>
<summary>中文翻译</summary>

订阅消耗不再计入福利签到门槛和消费赠送抽奖次数。混合扣费只计算余额支付的部分。

## 升级说明

安装福利中心 0.1.8 前，请先将 `kiroo92/TokenRouter-plugin-data` 升级到 **v0.7.6 或更高版本**。宿主提供余额消费字段 `balance_cost`；缺少这个字段时，插件拒绝结算消费奖励。

插件沿用 v0.1.7 的 SQLite 存储、DataDir 要求、金额精度及恢复机制。从 SQLite 迁移之前的版本升级时，请按 README 完成备份和迁移。

## 修复

- 签到资格按余额消费计算，排除订阅支付部分。
- 消费赠送抽奖次数使用同一份余额消费金额，混合扣费计入余额部分。
- 重复刷新和 SQLite 重开会保留已发次数，同一笔消费不会重复发放。

## 安装

通过现有签名来源更新，或上传对应操作系统和架构的安装包。签名公钥和来源 URL 保持一致。

- [安装及备份说明](https://github.com/kiroo92/tr-plugin-welfare/releases/download/v0.1.8/README.md)
- [所需宿主版本](https://github.com/kiroo92/TokenRouter-plugin-data/releases/tag/v0.7.6)

</details>
