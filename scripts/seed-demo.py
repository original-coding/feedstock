#!/usr/bin/env python3
"""feedstock 演示环境种子数据脚本。

前置：`scripts/demo-up.sh` 已启动 Compose 栈、生成证书，并准备好 Go 连接器运行时
（开发工作区为 `tmp/connector-binaries/` 三二进制 + 最小运行镜像；独立部署为快照 Dockerfile
构建的连接器镜像）。
本脚本只通过公开 API + 连接器本机接入接口工作，不直接改数据库：
  1. 初始化 admin、创建演示用户/用户组/连接器/PAT（固定演示密码）；
  2. 以 Docker 容器（Go 二进制，host 网络）启动两个本机连接器（张伟 9443 / 王强 9444），等待中心显示在线；
  3. 写入合成 Markdown 原文并接入 12 个演示项目（含 L1/L2、restricted、hidden、隐藏文件）；
  4. 构造 pending / active / rejected / revoked 授权、组授权、项目级管理权；
  5. 用公开 API 做一轮演示数据自检（检索可见性、访问状态、下载取数、待办），并写出：
     - tmp/demo/demo-info.json（0600；机器可读清单，不含 PAT/凭据）
     - tmp/demo/DEMO-SUMMARY.md（人可读的演示说明摘要）

全部数据为合成示例，用于本机演示；不要用于生产。
"""
from __future__ import annotations

import argparse
import json
import os
import re
import secrets
import shutil
import subprocess
import sys
import time
import urllib.parse
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "tests" / "e2e"))
import e2e_common as ec  # noqa: E402

ADMIN_USERNAME = "admin"
ADMIN_FINAL_PASSWORD = "DemoAdmin123"
USER_FINAL_PASSWORD = "DemoUser123"

USERS = [
    {
        "key": "zhangwei",
        "username": "zhangwei",
        "display_name": "张伟",
        "role": "运营负责人 / 资源所有者",
        "pat_name": "演示 CLI 令牌",
    },
    {
        "key": "lina",
        "username": "lina",
        "display_name": "李娜",
        "role": "运营分析 / 普通用户（运营分析组）",
        "pat_name": "演示脚本",
    },
    {
        "key": "wangqiang",
        "username": "wangqiang",
        "display_name": "王强",
        "role": "研发负责人 / 资源所有者",
        "pat_name": "演示脚本",
    },
    {
        "key": "chenjing",
        "username": "chenjing",
        "display_name": "陈静",
        "role": "市场专员 / 普通用户（运营分析组）",
        "pat_name": "演示脚本",
    },
]

GROUPS = [
    {"key": "ops", "name": "运营分析组", "owner": "zhangwei", "members": ["lina", "chenjing"]},
    {"key": "rd", "name": "研发文档组", "owner": "wangqiang", "members": ["lina"]},
]

# 连接器端口可由 DEMO_CONNECTOR_PORTS / --connector-ports 覆盖（按顺序对应 zhangwei、wangqiang）；
# 本地 MCP HTTP 回环端口可由 DEMO_CONNECTOR_MCP_PORTS / --connector-mcp-ports 覆盖（默认 9445,9446；
# 独立演示默认 9545,9546，见 scripts/demo.sh）。两个连接器的 MCP 端口必须显式分配：否则默认
# `listen_port + 1` 会让第一个连接器的 MCP 端口与第二个连接器的 HTTPS 端口冲突。
# 容器名前缀可由 CONNECTOR_CONTAINER_PREFIX / --connector-prefix 覆盖，用于隔离开发演示与独立部署演示。
CONNECTORS = [
    {"key": "zhangwei", "owner": "zhangwei", "port": 9443, "mcp_port": 9445, "label": "张伟的本机连接器"},
    {"key": "wangqiang", "owner": "wangqiang", "port": 9444, "mcp_port": 9446, "label": "王强的本机连接器"},
]
DEFAULT_CONNECTOR_PREFIX = "feedstock-dev-demo-connector"

# 演示项目：先接入填充项目，再间隔 1 秒接入重点展示项目，保证默认“按更新时间倒序”的顺序好看。
# 重点展示项目（后接入）顺序：研发知识库 → 客户成功案例库 → 运营周会 → 高管驾驶舱。
# 因此最新在前：高管驾驶舱（hidden，仅 owner/admin 可见）→ 运营周会 → 客户成功案例库 → 研发知识库 → 市场活动素材 …
FILLER_PROJECTS = [
    {
        "key": "interview",
        "name": "招聘面试题库",
        "summary": "各岗位面试题库、评估表与录用建议模板，供面试官统一评估标准",
        "tags": ["招聘", "面试", "人才"],
        "connector": "wangqiang",
        "discoverability": "public",
        "files": [
            {
                "path": "面试/题库.md",
                "summary": "产品、运营、研发岗位结构化面试题库与评分要点",
                "classification": "L2",
                "body": "## 通用能力\n\n- 请描述一次你主导的跨团队项目，以及如何协调分歧。\n- 遇到目标与资源冲突时，你会如何取舍？\n\n## 专业能力\n\n按岗位从业务理解、方案设计、协作推进三个维度提问，并给出 1-5 分评分锚点。",
            },
            {
                "path": "面试/评估表.md",
                "summary": "候选人面试评估表与录用建议模板",
                "classification": "L1",
                "body": "## 评估维度\n\n- 业务理解（20%）\n- 问题分析与解决（30%）\n- 协作与沟通（25%）\n- 学习与成长（25%）\n\n面试官需在面试结束后 24 小时内提交评估意见。",
            },
        ],
    },
    {
        "key": "cs_faq",
        "name": "客服常见问题",
        "summary": "客服高频问题、标准应答口径与客诉升级流程",
        "tags": ["客服", "FAQ", "流程"],
        "connector": "zhangwei",
        "discoverability": "public",
        "files": [
            {
                "path": "客服/FAQ.md",
                "summary": "常见客服问题与标准应答口径，含账号、订单与发票场景",
                "classification": "L1",
                "body": "## 账号与登录\n\n- 忘记密码：引导使用注册邮箱重置，并提醒检查垃圾邮件。\n- 账号被停用：说明原因并转交运营负责人处理。\n\n## 订单与发票\n\n- 发票抬头需与合同主体一致；修改抬头需提供书面确认。",
            },
            {
                "path": "客服/升级流程.md",
                "summary": "客诉升级与跨部门协作流程",
                "classification": "L1",
                "body": "## 升级分级\n\n- P1：影响资金或大面积用户，10 分钟内升级至值班负责人。\n- P2：单客户核心流程受阻，2 小时内给出处理方案。\n- P3：一般咨询，当日回复。",
            },
        ],
    },
    {
        "key": "quarterly",
        "name": "季度经营复盘",
        "summary": "季度经营数据复盘、偏差分析与下季度行动计划",
        "tags": ["经营", "复盘", "季度"],
        "connector": "zhangwei",
        "discoverability": "public",
        "files": [
            {
                "path": "复盘/经营分析.md",
                "summary": "季度经营数据复盘、偏差分析与改进举措",
                "classification": "L2",
                "body": "## 核心结论\n\n- 收入达成率 96%，主要缺口来自续约递延。\n- 毛利率环比提升 1.8 个百分点，交付人效改善明显。\n\n## 偏差分析\n\n重点客户回款周期拉长，需要加强回款过程管理。",
            },
            {
                "path": "复盘/行动计划.md",
                "summary": "下季度重点行动项与责任人",
                "classification": "L1",
                "body": "## 重点行动\n\n1. 建立重点客户回款周跟踪机制（责任人：张伟）。\n2. 优化交付模板与验收清单，缩短上线周期（责任人：王强）。\n3. 补充运营分析看板，统一指标口径（责任人：李娜）。",
            },
        ],
    },
    {
        "key": "sales_training",
        "name": "销售培训资料",
        "summary": "销售新人培训手册、客户拜访话术与异议处理案例",
        "tags": ["销售", "培训", "话术"],
        "connector": "wangqiang",
        "discoverability": "public",
        "files": [
            {
                "path": "培训/新人手册.md",
                "summary": "销售新人入职培训手册与 30 天学习路径",
                "classification": "L1",
                "body": "## 第一周\n\n- 了解产品定位、典型客户与核心价值主张。\n- 跟随资深销售完成至少 2 次客户拜访。\n\n## 第二至四周\n\n- 独立完成需求访谈与方案演示。\n- 通过模拟拜访考核后开始独立跟单。",
            },
            {
                "path": "培训/话术库.md",
                "summary": "客户拜访与异议处理话术库",
                "classification": "L1",
                "body": "## 常见异议\n\n- “你们和现有工具的区别是什么？”：从数据不出域、集中检索与受控取数三个角度说明。\n- “预算有限，能否先试用？”：提供小范围试点方案与验收标准。",
            },
        ],
    },
    {
        "key": "product",
        "name": "产品需求池",
        "summary": "产品需求收集、优先级评估、迭代排期与交付里程碑",
        "tags": ["产品", "需求", "排期"],
        "connector": "wangqiang",
        "discoverability": "public",
        "files": [
            {
                "path": "需求/需求池.md",
                "summary": "产品需求收集、优先级评估与状态跟踪",
                "classification": "L1",
                "body": "## 需求分级\n\n- P0：阻塞核心业务，当前迭代必须解决。\n- P1：影响效率或体验，排入下一迭代。\n- P2：体验优化，进入候选池。\n\n需求评审每周二下午进行，需提前提交业务价值与验收标准。",
            },
            {
                "path": "需求/排期.md",
                "summary": "迭代排期、负责人与交付里程碑",
                "classification": "L2",
                "body": "## 当前迭代\n\n- 数据接入性能优化（负责人：王强）\n- 审计查询筛选增强（负责人：李娜）\n\n## 下一迭代候选\n\n- 授权到期提醒、批量授权体验优化。",
            },
        ],
    },
    {
        "key": "finance",
        "name": "财务报销指南",
        "summary": "差旅、招待与日常报销流程指引及常见问题说明",
        "tags": ["财务", "报销", "流程"],
        "connector": "zhangwei",
        "discoverability": "public",
        "files": [
            {
                "path": "财务/报销流程.md",
                "summary": "差旅、招待与日常报销流程指引",
                "classification": "L1",
                "body": "## 报销流程\n\n1. 在财务系统提交报销单并上传合规票据。\n2. 部门负责人审批后，财务在 3 个工作日内复核。\n3. 复核通过后款项打至工资卡。\n\n## 注意事项\n\n差旅住宿标准按城市等级执行；招待费需注明事由与参与人数。",
            },
            {
                "path": "财务/常见问题.md",
                "summary": "报销常见问题与票据要求说明",
                "classification": "L1",
                "body": "## 常见问题\n\n- 电子发票可以重复报销吗？不可以，系统会按发票号查重。\n- 跨月发票可以报销吗？原则上应在费用发生当月提交。\n- 票据抬头错误怎么办？联系开票方红冲后重新开具。",
            },
        ],
    },
    {
        "key": "data_gov",
        "name": "数据治理规范",
        "summary": "核心指标口径、数据质量检查规则与问题上报流程",
        "tags": ["数据", "指标", "治理"],
        "connector": "zhangwei",
        "discoverability": "public",
        "files": [
            {
                "path": "规范/指标口径.md",
                "summary": "核心经营指标口径与统计边界说明",
                "classification": "L2",
                "body": "## 收入\n\n按合同确认口径统计，含续约与增购，不含递延部分。\n\n## 回款\n\n以银行到账日为准，跨期回款计入到账当期。\n\n## 活跃客户\n\n统计周期内至少有一次有效业务交互的客户数。",
            },
            {
                "path": "规范/质量检查.md",
                "summary": "数据质量检查规则与问题上报流程",
                "classification": "L1",
                "body": "## 检查规则\n\n- 必填字段完整性 ≥ 99.5%。\n- 金额字段需通过借贷平衡与异常值校验。\n- 每日凌晨自动跑批，异常结果通知数据负责人。",
            },
        ],
    },
    {
        "key": "market",
        "name": "市场活动素材",
        "summary": "市场活动策划方案、宣传物料、渠道投放计划与活动复盘素材",
        "tags": ["市场", "活动", "素材"],
        "connector": "wangqiang",
        "discoverability": "public",
        "hidden_paths": ["内部/预算底稿.md"],
        "files": [
            {
                "path": "活动/双十二方案.md",
                "summary": "双十二市场活动方案与预算分配",
                "classification": "L1",
                "body": "## 活动目标\n\n- 新增有效线索 500 条，重点覆盖运营与研发负责人。\n- 活动期间完成 3 场线上直播与 2 场客户闭门交流。\n\n## 预算分配\n\n内容制作 35%，渠道投放 45%，礼品与运营 20%。",
            },
            {
                "path": "物料/宣传文案.md",
                "summary": "活动宣传文案与渠道投放计划",
                "classification": "L1",
                "body": "## 主视觉文案\n\n“让数据留在该在的地方，让 agent 找到该找的数据。”\n\n## 渠道节奏\n\n- 预热期：公众号 + 社群 + 合作伙伴联合传播。\n- 爆发期：直播 + 案例文章 + 限时试用。",
            },
            {
                "path": "内部/预算底稿.md",
                "summary": "活动预算底稿与供应商报价（内部）",
                "classification": "L2",
                "body": "## 内部预算底稿\n\n- 直播执行：¥68,000\n- 内容制作：¥52,000\n- 渠道投放：¥90,000\n\n供应商报价与结算条款仅供内部评估使用。",
            },
        ],
    },
]

KEY_PROJECTS = [
    {
        "key": "rd",
        "name": "研发知识库",
        "summary": "研发编码规范、评审流程、上线检查清单与工程实践模板",
        "tags": ["研发", "规范", "流程", "模板"],
        "connector": "wangqiang",
        "discoverability": "public",
        "files": [
            {
                "path": "规范/编码规范.md",
                "summary": "研发编码规范、目录约定与代码评审要求",
                "classification": "L1",
                "body": "## 基本原则\n\n- 命名清晰优先于简短；公共接口必须有文档注释。\n- 错误必须显式处理，禁止吞掉异常。\n- 日志不得输出凭据、token、原文或个人敏感信息。\n\n## 评审要求\n\n每个变更至少一名同模块负责人评审；涉及接口/鉴权需增加评审人。",
            },
            {
                "path": "规范/评审流程.md",
                "summary": "需求评审、技术方案评审与发布检查流程",
                "classification": "L1",
                "body": "## 评审节点\n\n1. 需求评审：确认范围、验收标准与风险。\n2. 技术评审：确认架构、契约、迁移与回滚方案。\n3. 发布评审：确认上线清单、监控与应急联系人。",
            },
            {
                "path": "模板/上线检查单.md",
                "summary": "上线前检查清单与回滚预案模板",
                "classification": "L1",
                "body": "## 上线前\n\n- [ ] 契约/迁移已评审并合入\n- [ ] 关键路径集成测试通过\n- [ ] 监控与告警已配置\n- [ ] 回滚方案与负责人已确认\n\n## 上线后\n\n- [ ] 核心指标与错误日志观察 30 分钟\n- [ ] 验收记录已归档",
            },
        ],
    },
    {
        "key": "case",
        "name": "客户成功案例库",
        "summary": "重点客户交付复盘、解决方案沉淀、验收手册与续约跟进记录",
        "tags": ["客户", "案例", "交付", "复盘"],
        "connector": "zhangwei",
        "discoverability": "restricted",
        "files": [
            {
                "path": "客户/案例复盘.md",
                "summary": "重点客户交付复盘：业务背景、解决方案、落地结果与经验",
                "classification": "L2",
                "body": "## 客户背景\n\n某大型制造企业，数据分散在多个业务系统，内部检索与受控取数困难。\n\n## 解决方案\n\n- 在数据源侧部署连接器，原始文件不出域。\n- 中心只索引描述符，按项目与文件维度检索。\n- L2 文件通过申请与所有者审批后凭一次性 ticket 直连取数。\n\n## 落地结果\n\n- 数据发现时间从平均 2 天缩短到 10 分钟。\n- 敏感数据访问全部留痕，审批与撤销可追溯。",
            },
            {
                "path": "方案/交付手册.md",
                "summary": "标准交付流程、验收标准与风险清单",
                "classification": "L2",
                "body": "## 交付阶段\n\n1. 现状调研与数据盘点\n2. 连接器部署与项目接入\n3. 权限模型与审批流程配置\n4. 用户培训与试运行\n5. 正式验收与移交\n\n## 验收标准\n\n关键业务链路端到端跑通；越权访问被拒绝并留审计；原始数据不出域。",
            },
            {
                "path": "客户/续约记录.md",
                "summary": "重点客户续约进展、关键联系人跟进与风险提示",
                "classification": "L2",
                "body": "## 续约进展\n\n- A 客户：合同已进入审批流程，预计本月底完成签署。\n- B 客户：正在评估扩展新的业务部门，需安排二次方案沟通。\n\n## 风险提示\n\n重点关注客户内部数据合规评审周期，提前准备安全说明材料。",
            },
        ],
    },
    {
        "key": "weekly",
        "name": "运营周会",
        "summary": "公司级运营管理周会材料，覆盖收入回款、项目进度与人员安排",
        "tags": ["运营", "周会", "收入", "项目", "人员"],
        "connector": "zhangwei",
        "discoverability": "public",
        "files": [
            {
                "path": "收入/周报.md",
                "summary": "本周收入与回款周报，含重点客户回款进度与异常说明",
                "classification": "L2",
                "body": "## 本周收入概览\n\n- 本周确认收入 128 万元，环比增长 6%。\n- 重点客户 A 的回款已到账，客户 B 回款预计下周完成。\n\n## 异常说明\n\n某项目验收延期导致确认收入顺延，已在周会上同步改进措施。",
            },
            {
                "path": "项目/计划.md",
                "summary": "季度项目计划、里程碑与人员安排",
                "classification": "L1",
                "body": "## 本季度里程碑\n\n| 阶段 | 目标 | 负责人 |\n| --- | --- | --- |\n| 4 月 | 连接器试点上线 | 王强 |\n| 5 月 | 权限模型与审批流程上线 | 张伟 |\n| 6 月 | 运营分析看板试运行 | 李娜 |\n\n## 人员安排\n\n按项目制组建虚拟小组，每周五同步进度与风险。",
            },
            {
                "path": "人员/名单.md",
                "summary": "项目人员名单、职责分工与值班安排",
                "classification": "L1",
                "body": "## 项目成员\n\n- 项目负责人：张伟\n- 技术负责人：王强\n- 运营分析：李娜\n- 市场协同：陈静\n\n## 值班安排\n\n工作日按周轮值，负责数据接入与取数问题的第一响应。",
            },
            {
                "path": "会议纪要/第48周.md",
                "summary": "第48周运营周会纪要与行动项跟踪",
                "classification": "L1",
                "body": "## 决议事项\n\n1. 重点客户回款改为周跟踪，由张伟负责。\n2. 周会材料统一在数据目录中维护，按项目与密级管理。\n3. 下周起运营分析组按新指标口径输出日报。\n\n## 行动项\n\n- 李娜：整理回款进度周报模板（下周一前）。\n- 王强：补充交付验收清单（下周三前）。",
            },
        ],
    },
    {
        "key": "exec",
        "name": "高管驾驶舱",
        "summary": "管理层经营分析材料：利润、现金流、风险清单与应对预案（隐藏）",
        "tags": ["经营", "高管", "分析", "现金流"],
        "connector": "zhangwei",
        "discoverability": "hidden",
        "files": [
            {
                "path": "经营/月度分析.md",
                "summary": "月度经营分析、利润与现金流概览",
                "classification": "L2",
                "body": "## 月度经营概览\n\n- 营业收入、毛利率与净利润均达成预算目标。\n- 经营性现金流净额环比改善，主要来自回款周期缩短。\n\n## 管理层关注\n\n下月重点跟踪大客户续约与交付成本控制。",
            },
            {
                "path": "经营/风险清单.md",
                "summary": "经营风险清单与应对预案",
                "classification": "L2",
                "body": "## 主要风险\n\n- 大客户集中度偏高：推进新行业客户拓展。\n- 交付资源阶段性紧张：提前储备外部合作资源。\n- 合规要求变化：持续更新数据分级与权限策略。",
            },
        ],
    },
]

# 关键项目的接入顺序（越晚接入 updated_at 越新）。
# 市场活动素材虽定义在 FILLER_PROJECTS 中，但放在 key 阶段先接入，保证它排在研发知识库之后。
KEY_INGEST_ORDER = ["market", "rd", "case", "weekly", "exec"]


def log(msg: str) -> None:
    print(f"[seed-demo] {msg}", flush=True)


def read_env_file(path: Path) -> dict[str, str]:
    out: dict[str, str] = {}
    if not path.is_file():
        return out
    for line in path.read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        out[k.strip()] = v.strip()
    return out


def login(session: ec.Client, username: str, password: str) -> ec.Res:
    return session.call(
        "POST",
        "/auth/login",
        json_body={"username": username, "password": password},
        origin=True,
    )


def establish_password(base: str, origin: str, ca: str, username: str, candidates: list[str], final_password: str) -> ec.Client:
    """登录并确保密码为 final_password；返回已登录会话（含 session cookie）。"""
    last = None
    for pw in candidates:
        if not pw:
            continue
        session = ec.Client(base, origin, ca, name=f"{username}-login")
        r = login(session, username, pw)
        if r.status != 200:
            last = r
            continue
        if r.data.get("password_change_required"):
            rc = session.call(
                "POST",
                "/auth/password",
                json_body={"current_password": pw, "new_password": final_password},
                origin=True,
            )
            if rc.status != 204:
                raise RuntimeError(f"{username} 改密失败: HTTP {rc.status} code={rc.code}")
            # 改密会撤销全部会话；用新密码重新登录。
            session = ec.Client(base, origin, ca, name=f"{username}-relogin")
            r2 = login(session, username, final_password)
            if r2.status != 200:
                raise RuntimeError(f"{username} 新密码登录失败: HTTP {r2.status} code={r2.code}")
            return session
        if pw == final_password:
            return session
        last = r
    raise RuntimeError(
        f"{username} 无法登录（初始/演示密码均失败）: HTTP {getattr(last, 'status', '?')} code={getattr(last, 'code', '?')}；"
        "若已有旧数据卷，请先执行 bash scripts/demo-up.sh 重置演示环境。"
    )


def oauth_access_token(session: ec.Client, origin: str) -> str:
    verifier, challenge = ec.pkce_pair()
    state = secrets.token_urlsafe(12)
    redirect_uri = origin + "/oauth/callback"
    r = session.call(
        "GET",
        "/oauth/authorize",
        query={
            "response_type": "code",
            "client_id": "feedstock-web",
            "redirect_uri": redirect_uri,
            "code_challenge": challenge,
            "code_challenge_method": "S256",
            "state": state,
        },
        follow=False,
    )
    if r.status not in (302, 303, 307):
        raise RuntimeError(f"OAuth authorize 失败: HTTP {r.status} code={r.code}")
    loc = r.headers.get("Location", "")
    qs = urllib.parse.parse_qs(urllib.parse.urlparse(loc).query)
    code = (qs.get("code") or [""])[0]
    if not code:
        raise RuntimeError(f"OAuth authorize 未返回 code: {loc.split('?')[0]}")
    tr = session.call(
        "POST",
        "/oauth/token",
        form={
            "grant_type": "authorization_code",
            "code": code,
            "client_id": "feedstock-web",
            "redirect_uri": redirect_uri,
            "code_verifier": verifier,
        },
    )
    if tr.status != 200 or not (tr.data or {}).get("access_token"):
        raise RuntimeError(f"OAuth token 失败: HTTP {tr.status} code={tr.code}")
    return tr.data["access_token"]


def establish_api(base: str, origin: str, ca: str, username: str, candidates: list[str], final_password: str, pat_name: str) -> tuple[ec.Client, dict]:
    """建立用户会话 → access token → PAT；返回带 PAT 的 API Client。"""
    session = establish_password(base, origin, ca, username, candidates, final_password)
    token = oauth_access_token(session, origin)
    rp = session.call("POST", "/pats/create", json_body={"name": pat_name, "expires_in_days": 90}, bearer=token)
    if rp.status != 201 or not (rp.data or {}).get("token"):
        raise RuntimeError(f"{username} 创建 PAT 失败: HTTP {rp.status} code={rp.code}")
    pat = rp.data["token"]
    api = ec.Client(base, origin, ca, name=f"{username}-pat")
    api.set_bearer(pat)
    me = api.call("POST", "/auth/me")
    if me.status != 200:
        raise RuntimeError(f"{username} PAT /auth/me 失败: HTTP {me.status}")
    return api, {"pat": pat, "user": me.data}


def write_connector_config(demo_dir: Path, certs_dir: Path, base_url: str, connector_id: str, credential: str,
                           owner_key: str, port: int, mcp_port: int, pat: str) -> Path:
    cfg = {
        "connector_id": connector_id,
        "credential": credential,
        "center_url": base_url,
        "ca_cert_file": str(certs_dir / "ca.crt"),
        "listen_host": "0.0.0.0",
        "listen_port": port,
        "mcp_listen_port": mcp_port,
        "tls_cert_file": str(certs_dir / "connector.crt"),
        "tls_key_file": str(certs_dir / "connector.key"),
        "public_fetch_origin": f"https://127.0.0.1:{port}",
        "external_ip": "127.0.0.1",
        "extra_sans": [],
        "local_api_url": f"https://127.0.0.1:{port}",
        "storage_dir": str(demo_dir / "storage" / owner_key),
        "allowed_origins": [base_url],
        "software_version": "0.1.0-demo",
        "heartbeat_interval_ms": 15000,
    }
    # 每个连接器使用独立 data 目录：MCP 从 <config 所在目录>/secrets/pat.txt 读取 PAT。
    data_dir = demo_dir / owner_key
    secrets_dir = data_dir / "secrets"
    secrets_dir.mkdir(parents=True, exist_ok=True)
    os.chmod(data_dir, 0o700)
    os.chmod(secrets_dir, 0o700)
    pat_path = secrets_dir / "pat.txt"
    pat_path.write_text(pat + "\n", encoding="utf-8")
    os.chmod(pat_path, 0o600)
    path = data_dir / "connector.json"
    path.write_text(json.dumps(cfg, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    os.chmod(path, 0o600)
    return path


def resolve_connector_runtime(repo_root: Path) -> dict:
    """确定演示连接器运行方式（由 demo-up.sh 通过环境变量传入，或按现有产物推断）。

    返回：
      - binaries：{"mode": "binaries", "bin_dir": Path, "server": Path, "runtime_image": str}
        开发工作区路径：Go 三二进制挂载进最小运行镜像（host 网络）；
      - image：{"mode": "image", "image": str}
        独立部署路径：快照内 docker/connector.Dockerfile 构建的连接器镜像（不要求宿主机 Go/Node）。
    """
    mode = os.environ.get("DEMO_CONNECTOR_MODE", "").strip().lower()
    if not mode:
        bin_dir_raw = os.environ.get("DEMO_CONNECTOR_BIN_DIR") or str(repo_root / "tmp" / "connector-binaries")
        bin_dir = Path(bin_dir_raw)
        bin_dir = (bin_dir if bin_dir.is_absolute() else repo_root / bin_dir).resolve()
        if (bin_dir / "feedstock-connector").is_file():
            mode = "binaries"
        elif os.environ.get("DEMO_CONNECTOR_IMAGE", "").strip():
            mode = "image"
        else:
            raise RuntimeError(
                "未确定演示连接器运行方式：请通过 bash scripts/demo-up.sh 启动演示环境"
                "（开发工作区构建 tmp/connector-binaries/；独立部署构建连接器镜像）"
            )
    if mode == "binaries":
        bin_dir_raw = os.environ.get("DEMO_CONNECTOR_BIN_DIR") or str(repo_root / "tmp" / "connector-binaries")
        bin_dir = Path(bin_dir_raw)
        bin_dir = (bin_dir if bin_dir.is_absolute() else repo_root / bin_dir).resolve()
        server = bin_dir / "feedstock-connector"
        if not server.is_file() or not os.access(server, os.X_OK):
            raise RuntimeError(
                f"未找到连接器 Go 主二进制 {server}；请先执行 bash scripts/demo-up.sh（会自动构建连接器三二进制）"
            )
        runtime_image = os.environ.get("DEMO_CONNECTOR_RUNTIME_IMAGE", "").strip() or "debian:bookworm-slim"
        return {"mode": "binaries", "bin_dir": bin_dir, "server": server, "runtime_image": runtime_image}
    if mode == "image":
        image = os.environ.get("DEMO_CONNECTOR_IMAGE", "").strip()
        if not image:
            raise RuntimeError(
                "未设置 DEMO_CONNECTOR_IMAGE；请通过 bash scripts/demo-up.sh 启动（独立部署会从快照构建连接器镜像）"
            )
        return {"mode": "image", "image": image}
    raise RuntimeError(f"未知 DEMO_CONNECTOR_MODE: {mode!r}（可选 binaries、image）")


def start_connector(repo_root: Path, demo_dir: Path, owner_key: str, config_path: Path, container_prefix: str,
                    runtime: dict) -> tuple[str, str]:
    """以 Docker 容器（host 网络、挂载部署根目录同路径）启动 Go 连接器，使其在脚本退出后持续运行。

    返回 (容器名, 运行方式描述)。
    """
    if not shutil.which("docker"):
        raise RuntimeError("未找到 docker；演示连接器需要 Docker 容器才能持续运行")
    container = f"{container_prefix}-{owner_key}"
    subprocess.run(["docker", "rm", "-f", container], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
    uid = os.getuid() if hasattr(os, "getuid") else 1000
    gid = os.getgid() if hasattr(os, "getgid") else 1000
    repo_root = repo_root.resolve()
    cmd = [
        "docker", "run", "-d",
        "--name", container,
        "--network", "host",
        "--restart", "unless-stopped",
        "--user", f"{uid}:{gid}",
        "-e", "HOME=/tmp",
        "-w", str(repo_root),
        "-v", f"{repo_root}:{repo_root}",
    ]
    if runtime["mode"] == "binaries":
        bin_dir = runtime["bin_dir"].resolve()
        if not bin_dir.is_relative_to(repo_root):
            cmd += ["-v", f"{bin_dir}:{bin_dir}:ro"]
        # 直接以宿主机构建的 Go 二进制为 entrypoint（不依赖运行镜像内是否有该二进制/入口脚本）。
        cmd += ["--entrypoint", str(runtime["server"]), runtime["runtime_image"], "serve", "--config", str(config_path)]
        runtime_desc = f"binaries:{runtime['runtime_image']}"
    else:
        # 连接器镜像 entrypoint 即 /app/bin/feedstock-connector；用 serve 覆盖默认 CMD。
        cmd += [runtime["image"], "serve", "--config", str(config_path)]
        runtime_desc = f"image:{runtime['image']}"
    proc = subprocess.run(cmd, capture_output=True, text=True)
    if proc.returncode != 0:
        raise RuntimeError(f"启动演示连接器容器失败（{container}）: {proc.stderr.strip()[:300]}")
    (demo_dir / f"connector-{owner_key}.container").write_text(container + "\n", encoding="utf-8")
    # 容器 ID 仅用于诊断；停止由 demo-down.sh 按 .container 文件/容器名处理。
    (demo_dir / f"connector-{owner_key}.container-id").write_text(proc.stdout.strip()[:12] + "\n", encoding="utf-8")
    return container, runtime_desc


def wait_connector_online(admin: ec.Client, connector_id: str, owner_key: str, container: str, timeout: float = 30.0) -> dict:
    deadline = time.time() + timeout
    last = None
    while time.time() < deadline:
        r = admin.call("POST", "/connectors/detail", query={"connector_id": connector_id})
        last = r
        if r.status == 200 and (r.data or {}).get("online"):
            return r.data
        time.sleep(0.5)
    raise RuntimeError(
        f"连接器 {owner_key} 未在 {timeout:.0f}s 内上线: HTTP {getattr(last, 'status', '?')} code={getattr(last, 'code', '?')}；"
        f"查看容器日志: docker logs {container}"
    )


def project_file_content(title: str, body: str) -> str:
    return (
        f"# {title}\n\n"
        "> 示例数据：仅用于 feedstock 演示，不代表真实业务数据。\n\n"
        f"{body.strip()}\n"
    )


def demo_dir_for(repo_root: Path) -> Path:
    return repo_root / "tmp" / "demo"


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description="为 feedstock 演示环境灌入示例数据")
    ap.add_argument("--repo-root", default=str(ROOT))
    ap.add_argument("--demo-dir", default="")
    ap.add_argument("--base-url", default="")
    ap.add_argument("--ca-cert", default="")
    ap.add_argument("--center-port", default="")
    ap.add_argument("--connector-ports", default="", help="两个连接器宿主机端口，逗号分隔，默认 9443,9444（或 DEMO_CONNECTOR_PORTS）")
    ap.add_argument("--connector-mcp-ports", default="", help="两个连接器本地 MCP HTTP 回环端口，逗号分隔，默认 9445,9446（或 DEMO_CONNECTOR_MCP_PORTS）")
    ap.add_argument("--connector-prefix", default="", help="连接器容器名前缀（或 CONNECTOR_CONTAINER_PREFIX）")
    args = ap.parse_args(argv)

    repo_root = Path(args.repo_root).resolve()
    demo_dir = Path(args.demo_dir).resolve() if args.demo_dir else demo_dir_for(repo_root)
    certs_dir = repo_root / "tmp" / "certs"
    env_file = repo_root / "tmp" / "compose.env"
    env = read_env_file(env_file)

    center_port = args.center_port or env.get("CENTER_PORT") or "8443"
    connector_ports_raw = (
        args.connector_ports
        or env.get("DEMO_CONNECTOR_PORTS")
        or ",".join(str(c["port"]) for c in CONNECTORS)
    )
    try:
        connector_ports = [int(x.strip()) for x in connector_ports_raw.split(",") if x.strip()]
        center_port_int = int(center_port)
    except ValueError as exc:
        raise RuntimeError(f"连接器端口/中心端口配置非法: DEMO_CONNECTOR_PORTS={connector_ports_raw!r} CENTER_PORT={center_port!r}") from exc
    if len(connector_ports) != len(CONNECTORS):
        raise RuntimeError(f"DEMO_CONNECTOR_PORTS 需要 {len(CONNECTORS)} 个端口，实际: {connector_ports_raw!r}")
    if len(set(connector_ports)) != len(connector_ports) or center_port_int in connector_ports:
        raise RuntimeError(f"中心端口与连接器端口必须互不相同（CENTER_PORT={center_port_int}，连接器={connector_ports}）")
    for port in connector_ports:
        if not 1 <= port <= 65535:
            raise RuntimeError(f"连接器端口超出范围: {port}")
    connector_mcp_ports_raw = (
        args.connector_mcp_ports
        or os.environ.get("DEMO_CONNECTOR_MCP_PORTS")
        or env.get("DEMO_CONNECTOR_MCP_PORTS")
        or ",".join(str(c["mcp_port"]) for c in CONNECTORS)
    )
    try:
        connector_mcp_ports = [int(x.strip()) for x in connector_mcp_ports_raw.split(",") if x.strip()]
    except ValueError as exc:
        raise RuntimeError(f"连接器 MCP 端口配置非法: DEMO_CONNECTOR_MCP_PORTS={connector_mcp_ports_raw!r}") from exc
    if len(connector_mcp_ports) != len(CONNECTORS):
        raise RuntimeError(f"DEMO_CONNECTOR_MCP_PORTS 需要 {len(CONNECTORS)} 个端口，实际: {connector_mcp_ports_raw!r}")
    for port in connector_mcp_ports:
        if not 1 <= port <= 65535:
            raise RuntimeError(f"连接器 MCP 端口超出范围: {port}")
    all_reserved = [center_port_int, *connector_ports]
    if len(set(connector_mcp_ports)) != len(connector_mcp_ports) or any(p in all_reserved for p in connector_mcp_ports):
        raise RuntimeError(
            f"连接器 MCP 端口必须互不相同且不同于中心/连接器端口（MCP={connector_mcp_ports}，"
            f"中心={center_port_int}，连接器={connector_ports}）"
        )
    connector_specs = [{**cspec, "port": p, "mcp_port": mp}
                       for cspec, p, mp in zip(CONNECTORS, connector_ports, connector_mcp_ports)]
    connector_prefix = args.connector_prefix or env.get("CONNECTOR_CONTAINER_PREFIX") or DEFAULT_CONNECTOR_PREFIX
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", connector_prefix):
        raise RuntimeError(f"连接器容器名前缀非法: {connector_prefix!r}")
    base_url = (args.base_url or f"https://localhost:{center_port}").rstrip("/")
    origin = base_url
    ca_cert = str(Path(args.ca_cert).resolve() if args.ca_cert else certs_dir / "ca.crt")
    if not Path(ca_cert).is_file():
        raise RuntimeError(f"未找到 CA 证书 {ca_cert}；请先执行 bash scripts/demo-up.sh")
    if not env_file.is_file() and not args.base_url:
        raise RuntimeError(f"未找到 {env_file}；请先执行 bash scripts/demo-up.sh")

    admin_initial = env.get("ADMIN_INITIAL_PASSWORD", "")
    if not admin_initial and not args.base_url:
        raise RuntimeError("未在 tmp/compose.env 中找到 ADMIN_INITIAL_PASSWORD；请重新执行 scripts/demo-up.sh")

    demo_dir.mkdir(parents=True, exist_ok=True)
    # e2e_common 使用模块级 CA_CERT；让 connector_http/connector_download 使用当前证书。
    ec.CA_CERT = ca_cert

    # 连接器运行时：开发工作区为 Go 三二进制 + 最小运行镜像，独立部署为快照 Dockerfile 构建的镜像。
    connector_runtime = resolve_connector_runtime(repo_root)
    if connector_runtime["mode"] == "binaries":
        log(f"演示连接器运行时: Go 三二进制 {connector_runtime['bin_dir']}（运行镜像 {connector_runtime['runtime_image']}）")
    else:
        log(f"演示连接器运行时: 连接器镜像 {connector_runtime['image']}")

    def c(base: str, origin_: str, ca: str, name: str) -> ec.Client:
        return ec.Client(base, origin_, ca, name=name)

    # 0) 管理员：初始密码 → 强制改密为演示密码 → 重新登录/PKCE → PAT。
    log("初始化管理员账号（首次登录改密为演示密码）")
    admin_api, admin_info = establish_api(
        base_url,
        origin,
        ca_cert,
        ADMIN_USERNAME,
        [admin_initial, ADMIN_FINAL_PASSWORD],
        ADMIN_FINAL_PASSWORD,
        "演示管理脚本",
    )
    admin_user = admin_info["user"]
    if not admin_user.get("is_admin"):
        raise RuntimeError("预置 admin 账号未返回 is_admin=true")
    if admin_user.get("password_change_required"):
        raise RuntimeError("admin 改密失败：仍要求改密")
    if admin_user.get("display_name") != "系统管理员":
        ru = admin_api.call(
            "POST",
            "/users/update",
            query={"user_id": admin_user["user_id"]},
            json_body={"display_name": "系统管理员"},
        )
        if ru.status == 200:
            admin_user = ru.data
    admin = admin_api

    # 1) 用户、组、连接器。
    users: dict[str, dict] = {}
    log("创建演示用户（张伟 / 李娜 / 王强 / 陈静）")
    for spec in USERS:
        r = admin.call(
            "POST",
            "/users/create",
            json_body={"username": spec["username"], "display_name": spec["display_name"]},
        )
        if r.status != 201:
            raise RuntimeError(f"创建用户 {spec['username']} 失败: HTTP {r.status} code={r.code} {r.text[:120]}")
        u = r.data["user"]
        initial_password = r.data["initial_password"]
        api, info = establish_api(
            base_url,
            origin,
            ca_cert,
            spec["username"],
            [initial_password, USER_FINAL_PASSWORD],
            USER_FINAL_PASSWORD,
            spec["pat_name"],
        )
        users[spec["key"]] = {
            "user_id": u["user_id"],
            "username": spec["username"],
            "display_name": spec["display_name"],
            "role": spec["role"],
            "password": USER_FINAL_PASSWORD,
            "pat": info["pat"],
            "api": api,
        }

    groups: dict[str, dict] = {}
    log("创建用户组（运营分析组 / 研发文档组）")
    for gspec in GROUPS:
        r = admin.call(
            "POST",
            "/groups/create",
            json_body={"name": gspec["name"], "owner_id": users[gspec["owner"]]["user_id"]},
        )
        if r.status != 201:
            raise RuntimeError(f"创建用户组 {gspec['name']} 失败: HTTP {r.status} code={r.code}")
        g = r.data
        for member in gspec["members"]:
            rm = admin.call(
                "POST",
                "/groups/members/add",
                query={"group_id": g["group_id"]},
                json_body={"user_id": users[member]["user_id"]},
            )
            if rm.status != 204:
                raise RuntimeError(f"添加组成员 {member} 失败: HTTP {rm.status} code={rm.code}")
        groups[gspec["key"]] = {"group_id": g["group_id"], "name": g["name"], "owner": gspec["owner"], "members": gspec["members"]}

    connectors: dict[str, dict] = {}
    log("创建并启动演示连接器（" + " / ".join(f"{c['owner']} HTTPS {c['port']} MCP {c['mcp_port']}" for c in connector_specs) + "）")
    for cspec in connector_specs:
        owner = users[cspec["owner"]]
        r = owner["api"].call("POST", "/connectors/create")
        if r.status != 201:
            raise RuntimeError(f"创建连接器 {cspec['key']} 失败: HTTP {r.status} code={r.code}")
        conn = r.data["connector"]
        credential = r.data["credential"]
        cfg_path = write_connector_config(
            demo_dir, certs_dir, base_url, conn["connector_id"], credential, cspec["key"],
            cspec["port"], cspec["mcp_port"], owner["pat"],
        )
        container, runtime_desc = start_connector(
            repo_root, demo_dir, cspec["key"], cfg_path, connector_prefix, connector_runtime
        )
        detail = wait_connector_online(admin, conn["connector_id"], cspec["key"], container)
        connectors[cspec["key"]] = {
            "connector_id": conn["connector_id"],
            "owner": cspec["owner"],
            "port": cspec["port"],
            "mcp_port": cspec["mcp_port"],
            "label": cspec["label"],
            "config_path": str(cfg_path),
            "mcp_url": f"http://127.0.0.1:{cspec['mcp_port']}/mcp",
            "pat_file": str(cfg_path.parent / "secrets" / "pat.txt"),
            "container": container,
            "runtime": connector_runtime["mode"],
            "runtime_image": connector_runtime.get("image") or connector_runtime.get("runtime_image"),
            "runtime_desc": runtime_desc,
            "fetch_url": detail.get("fetch_url"),
            "credential": credential,  # 仅运行期使用，不写入 demo-info / 日志
        }

    # 2) 接入项目。
    all_projects = {p["key"]: p for p in FILLER_PROJECTS + KEY_PROJECTS}
    ingest_order = [p["key"] for p in FILLER_PROJECTS if p["key"] not in KEY_INGEST_ORDER] + KEY_INGEST_ORDER
    project_state: dict[str, dict] = {}
    input_root = demo_dir / "input"
    if input_root.exists():
        shutil.rmtree(input_root)

    log(f"接入 {len(ingest_order)} 个演示项目（先填充项目，再间隔接入重点展示项目）")
    for idx, pkey in enumerate(ingest_order):
        p = all_projects[pkey]
        if pkey in KEY_INGEST_ORDER:
            time.sleep(1.1)  # 保证重点项目的 updated_at 严格晚于前序项目，默认排序好看
        ckey = p["connector"]
        port = connectors[ckey]["port"]
        owner = users[ckey]
        pdir = input_root / pkey
        pdir.mkdir(parents=True, exist_ok=True)
        files_payload = []
        for f in p["files"]:
            content = project_file_content(f["path"].rsplit("/", 1)[-1].rsplit(".", 1)[0], f["body"])
            target = pdir / f["path"]
            target.parent.mkdir(parents=True, exist_ok=True)
            target.write_text(content, encoding="utf-8")
            content_hash = ec.sha256_hex(content.encode("utf-8"))
            files_payload.append(
                {
                    "path": f["path"],
                    "local_disk_path": str(target),
                    "summary": f["summary"],
                    "content_hash": content_hash,
                    "classification": f["classification"],
                }
            )
        body = {
            "schema_version": "1",
            "project": {"name": p["name"], "summary": p["summary"], "tags": p["tags"]},
            "files": files_payload,
        }
        r = ec.connector_http(
            "POST",
            "/v1/projects/ingest",
            headers={
                "Authorization": "Bearer " + owner["pat"],
                "X-Feedstock-Connector-Token": connectors[ckey]["credential"],
                "Content-Type": "application/json",
            },
            body=json.dumps(body, ensure_ascii=False).encode("utf-8"),
            host="127.0.0.1",
            port=port,
        )
        # 连接器凭据从配置读取（不放进脚本参数/日志）。
        if r.status == 401:
            raise RuntimeError(f"接入 {p['name']} 失败（凭据？）: HTTP 401 code={r.code}")
        if r.status != 200:
            raise RuntimeError(f"接入 {p['name']} 失败: HTTP {r.status} code={r.code} detail={r.text[:200]}")
        project_id = r.data["project_id"]
        status = r.data["status"]
        discoverability = p.get("discoverability", "public")
        if discoverability != "public":
            rp = owner["api"].call(
                "POST",
                "/projects/update",
                query={"project_id": project_id},
                json_body={"discoverability": discoverability},
            )
            if rp.status != 200:
                raise RuntimeError(f"设置项目 {p['name']} discoverability={discoverability} 失败: HTTP {rp.status} code={rp.code}")
        detail = owner["api"].call("POST", "/projects/detail", query={"project_id": project_id})
        if detail.status != 200:
            raise RuntimeError(f"读取项目详情 {p['name']} 失败: HTTP {detail.status} code={detail.code}")
        files_by_path = {f["path"]: f for f in detail.data.get("files", [])}
        hidden_paths = set(p.get("hidden_paths", []))
        for hp in hidden_paths:
            finfo = files_by_path.get(hp)
            if not finfo:
                raise RuntimeError(f"项目 {p['name']} 找不到要隐藏的文件 {hp}")
            rf = owner["api"].call(
                "POST",
                "/files/update",
                query={"file_id": finfo["file_id"]},
                json_body={"discoverability": "hidden"},
            )
            if rf.status != 200:
                raise RuntimeError(f"隐藏文件 {hp} 失败: HTTP {rf.status} code={rf.code}")
        if hidden_paths:
            detail = owner["api"].call("POST", "/projects/detail", query={"project_id": project_id})
            files_by_path = {f["path"]: f for f in detail.data.get("files", [])}
        project_state[pkey] = {
            "key": pkey,
            "project_id": project_id,
            "name": p["name"],
            "summary": p["summary"],
            "tags": p["tags"],
            "connector": ckey,
            "discoverability": discoverability,
            "ingest_status": status,
            "files": {
                path: {
                    "file_id": f["file_id"],
                    "path": f["path"],
                    "classification": f["classification"],
                    "discoverability": f["discoverability"],
                    "content_hash": f["content_hash"],
                    "summary": f["summary"],
                }
                for path, f in files_by_path.items()
            },
            "hidden_paths": sorted(hidden_paths),
        }
        log(f"  [{'key' if pkey in KEY_INGEST_ORDER else 'filler'}] {p['name']} → {status}（{len(files_payload)} 个文件，discoverability={discoverability}）")

    def pid_of(pkey: str) -> str:
        return project_state[pkey]["project_id"]

    def fid_of(pkey: str, path: str) -> str:
        return project_state[pkey]["files"][path]["file_id"]

    weekly_id = pid_of("weekly")
    case_id = pid_of("case")
    metric_id = fid_of("data_gov", "规范/指标口径.md")
    schedule_id = fid_of("product", "需求/排期.md")
    report_id = fid_of("weekly", "收入/周报.md")
    case_review_id = fid_of("case", "客户/案例复盘.md")

    zhangwei = users["zhangwei"]["api"]
    lina = users["lina"]["api"]
    wangqiang = users["wangqiang"]["api"]
    chenjing = users["chenjing"]["api"]

    grants: dict[str, dict] = {}

    def create_and_maybe_approve(key: str, creator: ec.Client, body: dict, approver: ec.Client | None = None, label: str = "") -> dict:
        r = creator.call("POST", "/grants/create", json_body=body)
        if r.status != 201:
            raise RuntimeError(f"创建授权 {key}（{label}）失败: HTTP {r.status} code={r.code} detail={r.text[:200]}")
        g = r.data
        gid = g["grant_id"]
        entry = {
            "grant_id": gid,
            "state": g.get("state"),
            "action": g.get("action"),
            "resources": body["resources"],
            "subject": body["subject"],
            "purpose": body["purpose"],
        }
        if approver is not None and g.get("state") == "pending":
            ra = approver.call("POST", "/grants/approve", query={"grant_id": gid})
            if ra.status != 200:
                raise RuntimeError(f"批准授权 {key} 失败: HTTP {ra.status} code={ra.code} detail={ra.text[:160]}")
            entry["state"] = ra.data.get("state")
            entry["expires_at"] = ra.data.get("expires_at")
        else:
            entry["expires_at"] = g.get("expires_at")
        grants[key] = entry
        return entry

    log("构造授权与审批数据（pending / active / rejected / revoked / 组授权 / 管理权）")

    # 1) 李娜：运营周会/收入周报 L2 → pending（留在张伟待办中现场批准）
    create_and_maybe_approve(
        "lina_pending_weekly_report",
        lina,
        {
            "resources": [{"type": "file", "id": report_id}],
            "subject": {"type": "user", "id": users["lina"]["user_id"]},
            "action": "fetch_raw",
            "purpose": "核对本周回款数据，准备周会汇报",
            "expires_in_days": 30,
        },
        label="李娜申请收入周报",
    )
    # 2) 陈静：数据治理规范/指标口径 L2 → pending（留在张伟待办）
    create_and_maybe_approve(
        "chenjing_pending_metric",
        chenjing,
        {
            "resources": [{"type": "file", "id": metric_id}],
            "subject": {"type": "user", "id": users["chenjing"]["user_id"]},
            "action": "fetch_raw",
            "purpose": "核对指标口径，更新日报模板",
            "expires_in_days": 14,
        },
        label="陈静申请指标口径",
    )
    # 3) 李娜：产品需求池/排期 L2 → 王强拒绝（rejected 示例）
    g_rej = create_and_maybe_approve(
        "lina_rejected_schedule",
        lina,
        {
            "resources": [{"type": "file", "id": schedule_id}],
            "subject": {"type": "user", "id": users["lina"]["user_id"]},
            "action": "fetch_raw",
            "purpose": "了解研发排期，协调运营活动上线",
            "expires_in_days": 14,
        },
        label="李娜申请排期",
    )
    rr = wangqiang.call(
        "POST",
        "/grants/reject",
        query={"grant_id": g_rej["grant_id"]},
        json_body={"reason": "排期信息暂不对外，请联系项目负责人"},
    )
    if rr.status != 200:
        raise RuntimeError(f"拒绝排期申请失败: HTTP {rr.status} code={rr.code}")
    grants["lina_rejected_schedule"]["state"] = rr.data.get("state")
    # 4) 陈静：运营周会/收入周报 L2 → 自行撤回（revoked 示例）
    g_rev = create_and_maybe_approve(
        "chenjing_revoked_report",
        chenjing,
        {
            "resources": [{"type": "file", "id": report_id}],
            "subject": {"type": "user", "id": users["chenjing"]["user_id"]},
            "action": "fetch_raw",
            "purpose": "临时查看收入数据",
            "expires_in_days": 7,
        },
        label="陈静申请收入周报",
    )
    rv = chenjing.call("POST", "/grants/revoke", query={"grant_id": g_rev["grant_id"]})
    if rv.status != 200:
        raise RuntimeError(f"撤回申请失败: HTTP {rv.status} code={rv.code}")
    grants["chenjing_revoked_report"]["state"] = rv.data.get("state")
    # 5) 张伟：项目级 view 授权给运营分析组（客户成功案例库，restricted，全 L2）→ 批准生效
    create_and_maybe_approve(
        "ops_group_view_case",
        zhangwei,
        {
            "resources": [{"type": "project", "id": case_id}],
            "subject": {"type": "group", "id": groups["ops"]["group_id"]},
            "action": "view",
            "purpose": "运营分析组查阅客户案例与交付手册",
            "expires_in_days": 60,
        },
        approver=zhangwei,
        label="运营分析组 view 客户成功案例库",
    )
    # 6) 李娜：客户成功案例库/客户案例复盘 L2 → 申请并由张伟批准（active，可直接下载）
    create_and_maybe_approve(
        "lina_active_case_review",
        lina,
        {
            "resources": [{"type": "file", "id": case_review_id}],
            "subject": {"type": "user", "id": users["lina"]["user_id"]},
            "action": "fetch_raw",
            "purpose": "复盘重点客户案例，准备分享材料",
            "expires_in_days": 30,
        },
        approver=zhangwei,
        label="李娜取数客户案例复盘",
    )
    # 7) 张伟：授予李娜运营周会项目级 manage_grants（L2 混合项目，按最高密级审批）→ 批准生效
    create_and_maybe_approve(
        "lina_manage_weekly",
        zhangwei,
        {
            "resources": [{"type": "project", "id": weekly_id}],
            "subject": {"type": "user", "id": users["lina"]["user_id"]},
            "action": "manage_grants",
            "purpose": "协助张伟管理周会材料的访问授权",
            "expires_in_days": 90,
        },
        approver=zhangwei,
        label="李娜管理权（运营周会）",
    )

    # 3) 演示数据自检（全部走公开 API）。
    log("自检演示数据（检索可见性、访问状态、下载取数、待办）")
    checks: list[str] = []

    def check(cond: bool, msg: str) -> None:
        if not cond:
            raise RuntimeError("演示数据自检失败：" + msg)
        checks.append(msg)

    def search(client: ec.Client, **params) -> dict:
        r = client.call("POST", "/search", query=params)
        if r.status != 200:
            raise RuntimeError(f"检索失败: HTTP {r.status} code={r.code} params={params}")
        return r.data

    def card_names(page: dict) -> list[str]:
        return [c["project_name"] for c in page.get("items", [])]

    lina_page = search(lina, page_size=20)
    lina_names = card_names(lina_page)
    check(lina_page.get("total") == 11, f"李娜应可见 11 个项目（12 个减去 hidden 高管驾驶舱），实际 {lina_page.get('total')}")
    check("运营周会" in lina_names and "客户成功案例库" in lina_names and "研发知识库" in lina_names, "李娜应可见运营周会/客户成功案例库/研发知识库")
    check("高管驾驶舱" not in lina_names, "李娜不应看到 hidden 项目高管驾驶舱")

    admin_page = search(admin, page_size=20)
    check(admin_page.get("total") == 12, f"管理员应可见 12 个项目，实际 {admin_page.get('total')}")
    check("高管驾驶舱" in card_names(admin_page), "管理员应可见 hidden 项目高管驾驶舱")
    wang_page = search(wangqiang, page_size=20)
    check("高管驾驶舱" not in card_names(wang_page), "王强不应看到他人 hidden 项目")

    kw = search(lina, q="收入", search_mode="keyword", page_size=20)
    check("运营周会" in card_names(kw), "关键词“收入”应命中运营周会")
    sem = search(lina, q="回款", search_mode="semantic", page_size=20)
    check("运营周会" in card_names(sem), "语义检索“回款”应命中运营周会")
    hyb = search(lina, q="客户案例", search_mode="hybrid", page_size=20)
    check("客户成功案例库" in card_names(hyb), "混合检索“客户案例”应命中客户成功案例库")
    filt = search(lina, classification="L2", page_size=20)
    check("运营周会" in card_names(filt) and "研发知识库" not in card_names(filt), "classification=L2 过滤应命中含 L2 文件的项目且排除纯 L1 研发知识库")

    # 详情访问状态
    lina_weekly = lina.call("POST", "/projects/detail", query={"project_id": weekly_id})
    check(lina_weekly.status == 200, "李娜应可查看运营周会详情")
    weekly_files = {f["path"]: f for f in lina_weekly.data.get("files", [])}
    check(weekly_files["收入/周报.md"]["access_status"] == "pending", "李娜对收入/周报.md 应为 pending")
    lina_plan = lina.call("POST", "/projects/detail", query={"project_id": pid_of("rd")})
    rd_files = {f["path"]: f for f in lina_plan.data.get("files", [])}
    check(rd_files["规范/编码规范.md"]["access_status"] == "direct", "李娜对研发知识库 L1 文件应为 direct")
    lina_case = lina.call("POST", "/projects/detail", query={"project_id": case_id})
    check(lina_case.status == 200, "李娜应可通过组 view 授权查看客户成功案例库")
    case_files = {f["path"]: f for f in lina_case.data.get("files", [])}
    check(case_files["客户/案例复盘.md"]["access_status"] == "granted", "李娜对客户/案例复盘.md 应为 granted")
    hidden_detail = lina.call("POST", "/projects/detail", query={"project_id": pid_of("exec")})
    check(hidden_detail.status == 404, "李娜访问 hidden 项目应 404")
    market_detail = lina.call("POST", "/projects/detail", query={"project_id": pid_of("market")})
    market_files = {f["path"]: f for f in market_detail.data.get("files", [])}
    check("内部/预算底稿.md" not in market_files, "隐藏文件不应出现在李娜的项目详情")
    chen_case = chenjing.call("POST", "/projects/detail", query={"project_id": case_id})
    check(chen_case.status == 200, "陈静应通过运营分析组 view 授权查看客户成功案例库")
    wang_case = wangqiang.call("POST", "/projects/detail", query={"project_id": case_id})
    check(wang_case.status == 404, "王强不应看到未授权的 restricted 项目")

    # 待办：张伟应有 2 条待审批（李娜收入周报、陈静指标口径）
    pending = zhangwei.call("POST", "/grants/list", query={"state": "pending"})
    check(pending.status == 200, "张伟查询待审批授权失败")
    pending_ids = {g["grant_id"] for g in pending.data or []}
    check(
        grants["lina_pending_weekly_report"]["grant_id"] in pending_ids
        and grants["chenjing_pending_metric"]["grant_id"] in pending_ids,
        "张伟待办应包含李娜收入周报与陈静指标口径两条 pending 申请",
    )
    check(len(pending.data or []) == 2, f"张伟应有 2 条 pending 待办，实际 {len(pending.data or [])}")

    # 取数：李娜下载已授权的客户案例复盘（ticket → 连接器核销 → 完整字节/hash）。
    ft = lina.call("POST", "/files/fetch-ticket", query={"file_id": case_review_id})
    check(ft.status == 200, f"李娜取数客户案例复盘应签发 ticket，实际 HTTP {ft.status} code={ft.code}")
    ticket = ft.data["ticket"]
    dl_port = connectors[project_state["case"]["connector"]]["port"]
    dl = ec.connector_download(ticket, case_review_id, host="localhost", port=dl_port, origin=origin)
    check(dl.status == 200, f"直连连接器取数应成功，实际 HTTP {dl.status}")
    expected_hash = project_state["case"]["files"]["客户/案例复盘.md"]["content_hash"]
    check(ec.sha256_hex(dl.raw) == expected_hash, "下载内容 hash 应与描述符 content_hash 一致")
    check(len(dl.raw) > 100, "下载内容应非空")

    # 4) 写出 demo-info.json / DEMO-SUMMARY.md。
    info = {
        "generated_at": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "base_url": base_url,
        "ca_cert": ca_cert,
        "accounts": {
            "admin": {
                "username": ADMIN_USERNAME,
                "display_name": admin_user.get("display_name", "系统管理员"),
                "password": ADMIN_FINAL_PASSWORD,
                "role": "系统管理员",
            },
            **{
                key: {
                    "username": u["username"],
                    "display_name": u["display_name"],
                    "password": u["password"],
                    "role": u["role"],
                    "user_id": u["user_id"],
                }
                for key, u in users.items()
            },
        },
        "groups": {k: {"group_id": v["group_id"], "name": v["name"], "owner": v["owner"], "members": v["members"]} for k, v in groups.items()},
        "connectors": {
            k: {
                "connector_id": v["connector_id"],
                "owner": v["owner"],
                "port": v["port"],
                "mcp_port": v["mcp_port"],
                "label": v["label"],
                "fetch_url": v["fetch_url"],
                "config_path": v["config_path"],
                "mcp_url": v["mcp_url"],
                "pat_file": v["pat_file"],
                "container": v["container"],
                "runtime": v["runtime"],
                "runtime_image": v["runtime_image"],
            }
            for k, v in connectors.items()
        },
        "projects": project_state,
        "grants": grants,
        "checks": checks,
    }
    info_path = demo_dir / "demo-info.json"
    info_path.write_text(json.dumps(info, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
    os.chmod(info_path, 0o600)

    def account_line(key: str) -> str:
        a = info["accounts"][key]
        return f"| `{a['username']}` | {a['display_name']} | `{a['password']}` | {a['role']} |"

    if connector_runtime["mode"] == "binaries":
        runtime_summary = (
            f"Go 三二进制 `{connector_runtime['bin_dir']}`"
            f"（运行镜像 `{connector_runtime['runtime_image']}`）"
        )
    else:
        runtime_summary = f"连接器镜像 `{connector_runtime['image']}`（由快照内 `docker/connector.Dockerfile` 构建）"

    summary = f"""# feedstock 演示环境摘要

> 生成时间：{info['generated_at']}（本机演示环境，全部为合成示例数据）
> 访问地址：{base_url}/
> CA 证书：{ca_cert}（导入受信任根证书，或仅在演示浏览器中临时忽略证书错误）

## 演示账号（固定密码）

| 用户名 | 显示名 | 演示密码 | 角色 |
| --- | --- | --- | --- |
{account_line('admin')}
{account_line('zhangwei')}
{account_line('lina')}
{account_line('wangqiang')}
{account_line('chenjing')}

> 首次打开页面：先访问 `{base_url}/login`，用上表账号登录；演示账号均已改密为上述密码，无需走首次改密。

## 演示数据

- 用户组：运营分析组（owner 张伟；成员 李娜、陈静）、研发文档组（owner 王强；成员 李娜）。
- 连接器：张伟的本机连接器（{connectors['zhangwei']['port']}，在线）、王强的本机连接器（{connectors['wangqiang']['port']}，在线）。
- 项目（12 个，按默认更新时间倒序）：
  - 高管驾驶舱（hidden，2 个 L2 文件，仅 owner 张伟 / admin 可见）
  - 运营周会（L1/L2 混合，4 个文件；收入/周报.md 为 L2）
  - 客户成功案例库（restricted，3 个 L2 文件；运营分析组有 view，李娜有案例复盘 fetch_raw）
  - 研发知识库（L1，3 个文件）
  - 市场活动素材（2 个 L1 + 1 个 hidden L2 文件：内部/预算底稿.md）
  - 数据治理规范（L1/L2 混合）、产品需求池（L1/L2 混合）、季度经营复盘、财务报销指南、销售培训资料、招聘面试题库、客服常见问题
- 授权状态：
  - pending：李娜申请 `运营周会/收入/周报.md`（fetch_raw）；陈静申请 `数据治理规范/规范/指标口径.md`（fetch_raw）→ 张伟待办可现场批准/拒绝
  - active：运营分析组 → 客户成功案例库（view）；李娜 → 客户成功案例库/客户/案例复盘.md（fetch_raw，可下载）；李娜 → 运营周会（项目级 manage_grants）
  - rejected：李娜 → 产品需求池/需求/排期.md（王强拒绝）
  - revoked：陈静 → 运营周会/收入/周报.md（本人撤回）
- 审计：以上登录、建号、建组、接入、授权、审批、下载均已产生审计记录。

## 关于连接器与下载

- 两个连接器以 Docker 容器（`{connectors['zhangwei']['container']}` / `{connectors['wangqiang']['container']}`，host 网络、挂载当前部署根目录同路径）后台运行，运行时为 {runtime_summary}；各连接器配置与 PAT 在 `tmp/demo/<owner>/`，日志用 `docker logs <容器名>` 查看，凭据不落文档；停止演示用 `bash scripts/demo-down.sh`（独立部署用 `./demo.sh down`）。
- 本地 MCP：张伟 `{connectors['zhangwei']['mcp_url']}`（PAT 文件 `tmp/demo/zhangwei/secrets/pat.txt`）；王强 `{connectors['wangqiang']['mcp_url']}`（PAT 文件 `tmp/demo/wangqiang/secrets/pat.txt`）；客户端请求使用 `Authorization: Bearer <PAT>`，Host 由 URL 自动匹配。`demo-info.json` 含 `mcp_url`/`pat_file`。
- 浏览器下载走中心签发 ticket → 浏览器直连连接器 HTTPS → SHA-256 校验；浏览器需信任 `{ca_cert}`（详见 `docs/demo.md`）。
- 连接器当前在线；若手动关闭/撤销凭据，对应项目会显示离线、取数失败，可重启 `bash scripts/demo-up.sh`（独立部署用 `./demo.sh up`）重置演示数据。

## 自检结果（{len(checks)} 项）

{chr(10).join('- ' + c for c in checks)}

详细机器可读清单（含项目/文件 ID、授权 ID、连接器 ID）：`tmp/demo/demo-info.json`（0600，不提交）。
"""
    summary_path = demo_dir / "DEMO-SUMMARY.md"
    summary_path.write_text(summary, encoding="utf-8")

    log("演示数据就绪：")
    log(f"  访问地址: {base_url}/")
    log(f"  演示账号: admin/{ADMIN_FINAL_PASSWORD}（管理员），zhangwei、lina、wangqiang、chenjing/{USER_FINAL_PASSWORD}（普通演示账号）")
    log(f"  项目 {len(project_state)} 个，授权 {len(grants)} 条（pending 2 / active 3 / rejected 1 / revoked 1）")
    log(f"  摘要: {summary_path.relative_to(repo_root)}；清单: {info_path.relative_to(repo_root)}")
    log(f"  自检 {len(checks)} 项全部通过")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main(sys.argv[1:]))
    except Exception as exc:  # noqa: BLE001
        print(f"[seed-demo] ERROR: {exc}", file=sys.stderr)
        sys.exit(1)
