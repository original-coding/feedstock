#!/usr/bin/env python3
# -*- coding: utf-8 -*-
"""feedstock 技术架构图生成器（纯标准库，无第三方依赖）。

用法：
  python3 docs/architecture/generate_architecture_svg.py > docs/architecture/feedstock-architecture.svg

图的纵向分区（从左到右）：
  ① 数据治理（外部系统）  ② 域内连接器（私有域）  ③ 集中式搜索服务（公共域）  ④ 数据检索与获取（外部系统）
横向箭头标注 1-7 号跨域交互；⚡ 标注复杂度热点。
"""

import math
import os
import sys

# ---------------------------------------------------------------- 画布与调色板
W, H = 2060, 1310
WATERMARK = "--watermark" in sys.argv
COLW = 430
COLX = [46, 560, 1074, 1588]
INNER = 402  # 列内卡片宽度（列宽 - 2*14）

INK = "#0F172A"
BODY = "#334155"
MUTED = "#64748B"
FAINT = "#8B97A8"
LINE = "#E3E8F1"
PAGE = "#F4F6FB"

AMBER_C, AMBER_BG, AMBER_BD = "#B45309", "#FFFBF3", "#F2D9AF"
GREEN_C, GREEN_BG, GREEN_BD = "#047857", "#F1FAF6", "#B7E4D3"
BLUE_C, BLUE_BG, BLUE_BD = "#1D4ED8", "#F2F6FF", "#C2D4F6"
VIOLET_C, VIOLET_BG, VIOLET_BD = "#6D28D9", "#F7F4FF", "#D7CAF6"
WARN, WARN_BG, WARN_BD = "#C2410C", "#FFF4EA", "#FBD3B4"
WHITE = "#FFFFFF"

FONT = ("'Noto Sans CJK SC','Source Han Sans SC','PingFang SC',"
        "'Microsoft YaHei','Segoe UI',sans-serif")

out = []
warn_count = 0


def add(s):
    out.append(s)


def esc(s):
    return (s.replace("&", "&amp;").replace("<", "&lt;").replace(">", "&gt;"))


def tw(s, fs):
    """粗略估算文本宽度（中文≈1em，拉丁字母≈0.56em）。"""
    w = 0.0
    for ch in s:
        o = ord(ch)
        if o > 0x2E80:
            w += fs
        elif ch in "·•":
            w += fs * 0.62
        elif ch in " .,:;'|!":
            w += fs * 0.34
        elif ch.isupper():
            w += fs * 0.68
        elif ch.isdigit():
            w += fs * 0.58
        else:
            w += fs * 0.56
    return w


def T(x, y, s, fs=11.5, fill=BODY, weight="400", anchor="start", ls=None, op=None):
    a = f' letter-spacing="{ls}"' if ls else ""
    o = f' opacity="{op}"' if op is not None else ""
    return (f'<text x="{x:.1f}" y="{y:.1f}" font-size="{fs}" fill="{fill}" '
            f'font-weight="{weight}" text-anchor="{anchor}"{a}{o}>{esc(s)}</text>')


def rect(x, y, w, h, rx=0, fill=WHITE, stroke=None, sw=1, dash=None, op=None,
         shadow=False):
    extra = ""
    if stroke:
        extra += f' stroke="{stroke}" stroke-width="{sw}"'
    if dash:
        extra += f' stroke-dasharray="{dash}"'
    if op is not None:
        extra += f' opacity="{op}"'
    if shadow:
        extra += ' filter="url(#sh)"'
    return (f'<rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h:.1f}" '
            f'rx="{rx}" fill="{fill}"{extra}/>')


# ---------------------------------------------------------------- 形状助手
COLOR_ID = {GREEN_C: "g", BLUE_C: "b", VIOLET_C: "v", MUTED: "n", WARN: "w"}


def rpath(pts, r=12):
    if len(pts) < 3:
        return "M" + " L".join(f"{x:.1f},{y:.1f}" for x, y in pts)
    d = [f"M{pts[0][0]:.1f},{pts[0][1]:.1f}"]
    for i in range(1, len(pts) - 1):
        x0, y0 = pts[i - 1]
        x1, y1 = pts[i]
        x2, y2 = pts[i + 1]
        v1 = (x1 - x0, y1 - y0)
        v2 = (x2 - x1, y2 - y1)
        l1 = math.hypot(*v1)
        l2 = math.hypot(*v2)
        if l1 == 0 or l2 == 0:
            continue
        rr = min(r, l1 / 2.0, l2 / 2.0)
        p1 = (x1 - v1[0] / l1 * rr, y1 - v1[1] / l1 * rr)
        p2 = (x1 + v2[0] / l2 * rr, y1 + v2[1] / l2 * rr)
        d.append(f"L{p1[0]:.1f},{p1[1]:.1f} Q{x1:.1f},{y1:.1f} {p2[0]:.1f},{p2[1]:.1f}")
    d.append(f"L{pts[-1][0]:.1f},{pts[-1][1]:.1f}")
    return " ".join(d)


def arrow(pts, color=MUTED, w=2.2, dash=None, head=True):
    da = f' stroke-dasharray="{dash}"' if dash else ""
    mk = f' marker-end="url(#ar-{COLOR_ID.get(color, "n")})"' if head else ""
    add(f'<path d="{rpath(pts)}" fill="none" stroke="{color}" stroke-width="{w}"'
        f'{da}{mk} stroke-linecap="round" stroke-linejoin="round"/>')


def tag(cx, cy, num, text, color, fs=10.5):
    """编号 + 说明的浮动标签（白底，压在箭头之上）。"""
    w = 26 + tw(text, fs) + 12
    x = cx - w / 2
    add(f'<rect x="{x:.1f}" y="{cy - 12:.1f}" width="{w:.1f}" height="24" rx="12" '
        f'fill="{WHITE}" stroke="{color}" stroke-opacity="0.35" stroke-width="1"/>')
    add(f'<circle cx="{x + 15:.1f}" cy="{cy:.1f}" r="9" fill="{color}"/>')
    add(T(x + 15, cy + 3.6, str(num), 10.5, WHITE, "700", "middle"))
    add(T(x + 26, cy + 3.8, text, fs, color, "600"))


def pill(x, y, text, fg, bg, fs=10.5, h=22, pad=10, bold="600"):
    w = tw(text, fs) + pad * 2
    add(f'<rect x="{x:.1f}" y="{y:.1f}" width="{w:.1f}" height="{h}" rx="{h / 2}" fill="{bg}"/>')
    add(T(x + pad, y + h / 2 + fs * 0.36, text, fs, fg, bold))
    return x + w


def chips(x, y, items, color, bg, fs=10, h=24, gap=8):
    cx = x
    for it in items:
        cx = pill(cx, y, it, color, bg, fs=fs, h=h) + gap
    return cx - gap


def mini(x, y, w, h, title, sub, lines, color):
    add(rect(x, y, w, h, 9, WHITE, LINE, 1))
    add(f'<rect x="{x:.1f}" y="{y + 8:.1f}" width="3" height="{h - 16:.1f}" rx="1.5" fill="{color}" opacity="0.55"/>')
    add(T(x + 11, y + 19, title, 11.5, color, "700"))
    add(T(x + 11, y + 32, sub, 9.2, FAINT))
    for i, l in enumerate(lines):
        add(T(x + 11, y + 48 + i * 13.5, l, 9.6, BODY))


# ---------------------------------------------------------------- 卡片
class Card:
    def __init__(self, x, y, w, h, title, en="", lines=(), color=BLUE_C,
                 footer="", cplx="", body_fs=11.4, lh=18.0, rail=False):
        self.x, self.y, self.w, self.h = x, y, w, h
        self.title, self.en, self.lines = title, en, list(lines)
        self.color, self.footer, self.cplx = color, footer, cplx
        self.body_fs, self.lh, self.rail = body_fs, lh, rail
        need = 24 + (17 if en else 0) + len(lines) * lh
        if cplx:
            need += 30
        if need > h - 6:
            global warn_count
            warn_count += 1
            print(f"[warn] {title}: 内容需 {need:.0f}px > 卡片 {h}px", file=sys.stderr)

    def draw(self):
        add(rect(self.x, self.y, self.w, self.h, 11, WHITE, LINE, 1, shadow=True))
        add(f'<rect x="{self.x:.1f}" y="{self.y + 12:.1f}" width="3.5" '
            f'height="{self.h - 24:.1f}" rx="1.75" fill="{self.color}"/>')
        tx = self.x + 16
        add(T(tx, self.y + 25, self.title, 13.8, INK, "700"))
        yy = self.y + 43
        if self.en:
            add(T(tx, yy, self.en, 9.8, FAINT, "400", ls="0.2"))
            yy += 17
        else:
            yy -= 4
        start = yy + 6
        if self.rail:
            add(f'<line x1="{tx + 4.5:.1f}" y1="{start - 8:.1f}" x2="{tx + 4.5:.1f}" '
                f'y2="{start + (len(self.lines) - 1) * self.lh + 2:.1f}" '
                f'stroke="{self.color}" stroke-width="1.2" opacity="0.3"/>')
        for i, l in enumerate(self.lines):
            by = start + i * self.lh
            if self.rail:
                add(f'<circle cx="{tx + 4.5:.1f}" cy="{by - 4:.1f}" r="2.6" fill="{self.color}"/>')
                add(T(tx + 15, by, l, self.body_fs, BODY))
            else:
                add(f'<circle cx="{tx + 3:.1f}" cy="{by - 4:.1f}" r="2" fill="{self.color}" opacity="0.55"/>')
                add(T(tx + 12, by, l, self.body_fs, BODY))
        if self.cplx:
            cy = self.y + self.h - (34 if not self.footer else 48)
            add(f'<rect x="{tx:.1f}" y="{cy:.1f}" width="{tw(self.cplx, 10.2) + 34:.1f}" '
                f'height="22" rx="11" fill="{WARN_BG}" stroke="{WARN_BD}" stroke-width="1"/>')
            add(T(tx + 12, cy + 15, "⚡", 10.5, WARN, "700"))
            add(T(tx + 28, cy + 15, self.cplx, 10.2, WARN, "600"))
        if self.footer:
            add(T(tx, self.y + self.h - 13, self.footer, 10.0, FAINT))


# ---------------------------------------------------------------- 文档骨架
def build():
    add(f'<?xml version="1.0" encoding="UTF-8"?>')
    add(f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 {W} {H}" '
        f'width="{W}" height="{H}" font-family="{FONT}">')
    add('<title>feedstock 技术架构图（待确认草案）</title>')
    add('<desc>数据治理 → 域内连接器 → 集中式搜索服务 → 数据检索与获取 的横向架构，'
        '标注 7 条跨域交互与复杂度热点。状态：待确认（业务流程未定稿）。</desc>')
    add('<defs>')
    add('<filter id="sh" x="-4%" y="-6%" width="108%" height="116%">'
        '<feDropShadow dx="0" dy="2" stdDeviation="3" flood-color="#0F172A" flood-opacity="0.07"/></filter>')
    add('<linearGradient id="pg" x1="0" y1="0" x2="0" y2="1">'
        f'<stop offset="0" stop-color="#FFFFFF"/><stop offset="1" stop-color="{PAGE}"/></linearGradient>')
    for color in COLOR_ID:
        add(f'<marker id="ar-{COLOR_ID[color]}" viewBox="0 0 10 10" refX="9.2" refY="5" '
            f'markerWidth="10" markerHeight="10" markerUnits="userSpaceOnUse" orient="auto">'
            f'<path d="M0,0.4 L10,5 L0,9.6 z" fill="{color}"/></marker>')
    add('</defs>')

    add(f'<rect width="{W}" height="{H}" fill="url(#pg)"/>')

    # ---- 标题
    add(rect(46, 34, 5, 46, 2.5, BLUE_C))
    add(T(64, 62, "feedstock 技术架构", 27, INK, "700", ls="0.4"))
    add(T(64, 88, "面向 LLM / agent 的数据供给层：原始数据留域，中心只检索摘要，按标准与权限回源取数",
          12.2, MUTED))
    status_txt = "业务流程未定稿 · 1–7 交互与链路为草案"
    status_w = tw(status_txt, 10.2)
    chip_w = tw("待确认", 10.5) + 20
    chip_x = 2014 - status_w - 10 - chip_w
    add(rect(chip_x, 38, chip_w, 20, 10, "#FFF1E3", "#F5CDA8", 1))
    add(T(chip_x + chip_w / 2, 52, "待确认", 10.5, WARN, "700", "middle"))
    add(T(2014, 52, status_txt, 10.2, WARN, "600", anchor="end"))
    add(T(2014, 74, "v0.1 · 架构草案（据 docs/prompts/1-技术架构生成提示词.md）",
          10.4, FAINT, anchor="end"))
    add(f'<line x1="46" y1="102" x2="2014" y2="102" stroke="{LINE}" stroke-width="1"/>')

    # ---- 域边界（先画，压在最底层）
    for bx in (518, 1032, 1546):
        add(f'<line x1="{bx}" y1="146" x2="{bx}" y2="1012" stroke="#CBD5E1" '
            f'stroke-width="1" stroke-dasharray="3 8" opacity="0.85"/>')
    for bx, lab in ((518, "治理 → 连接器"), (1032, "私有域 → 公共域"), (1546, "中心 → 消费")):
        add(T(bx, 136, lab, 9.4, FAINT, anchor="middle", ls="0.6"))

    # ---- 列头
    zones = [
        dict(n="A", title="数据治理", zone="外部系统 · 生产端", badge="产出描述符",
             c=AMBER_C, bg=AMBER_BG, bd=AMBER_BD),
        dict(n="B", title="域内数据连接器", zone="私有域 · 数据拥有方", badge="原文不出域",
             c=GREEN_C, bg=GREEN_BG, bd=GREEN_BD),
        dict(n="C", title="集中式搜索服务", zone="公共域 · 只索引描述符", badge="单核多表面",
             c=BLUE_C, bg=BLUE_BG, bd=BLUE_BD),
        dict(n="D", title="数据检索与获取", zone="外部系统 · 消费端", badge="按需最小披露",
             c=VIOLET_C, bg=VIOLET_BG, bd=VIOLET_BD),
    ]
    for i, z in enumerate(zones):
        x = COLX[i]
        add(rect(x, 142, COLW, 76, 14, z["bg"], z["bd"], 1.2))
        add(f'<rect x="{x + 14:.1f}" y="152" width="36" height="36" rx="18" fill="{z["c"]}"/>')
        add(T(x + 32, 176, z["n"], 16, WHITE, "700", "middle"))
        add(T(x + 60, 170, z["title"], 18.5, INK, "700"))
        add(T(x + 60, 192, z["zone"], 11.2, z["c"], "500"))
        bw = tw(z["badge"], 10.2) + 20
        add(rect(x + COLW - 16 - bw, 158, bw, 22, 11, WHITE, z["bd"], 1))
        add(T(x + COLW - 16 - bw / 2, 173, z["badge"], 10.2, z["c"], "600", "middle"))

    # ---- 虚线容器
    for i, z in enumerate(zones):
        add(rect(COLX[i], 228, COLW, 782, 18, z["bg"], z["bd"], 1.2, dash="6 5"))

    bx = [x + 14 for x in COLX]

    # ================================================== ① 数据治理
    Card(bx[0], 246, INNER, 176, "数据源（异构输入）", "Sources · 原始字节留在这里",
         ["文档：doc / ppt / pdf / txt / markdown",
          "媒体：图片 / 音频 / 视频 / 大文件",
          "系统：GitLab / 禅道 / 企业微信 / 工单",
          "存量库与日志：待接入的长尾系统"],
         color=AMBER_C, footer="四种来源 = 四种解析与切分路径").draw()

    Card(bx[0], 444, INNER, 120, "治理执行者", "Governance · 谁在产出描述符",
         ["Agent 治理流水线：抽取 · 切分 · 摘要 · 打标",
          "传统数据治理工具：ETL / 元数据平台",
          "人工整理与审核：兜底与校正"],
         color=AMBER_C, lh=17.5, footer="三种主体共用同一份接入标准").draw()

    # 治理产物：双产物并排
    cx0 = bx[0]
    add(rect(cx0, 586, INNER, 220, 11, WHITE, LINE, 1, shadow=True))
    add(f'<rect x="{cx0}" y="598" width="3.5" height="196" rx="1.75" fill="{AMBER_C}"/>')
    add(T(cx0 + 16, 611, "治理产物", 13.8, INK, "700"))
    add(T(cx0 + 88, 611, "两份产物，两条路径", 9.8, FAINT))
    add(T(cx0 + 16, 629, "Artifacts · 一份留域，一份出域", 9.8, FAINT, ls="0.2"))
    mini(cx0 + 16, 646, 181, 118, "原始数据目录", "files · 留域",
         ["目录结构 + 文件字节", "供资源访问服务读取", "整份原文不出域"], AMBER_C)
    mini(cx0 + 205, 646, 181, 118, "描述符 Descriptor", "JSON · 出域",
         ["语义摘要 · 结构 · 样例", "locator · 访问策略", "版本 · 新鲜度 · 质量"], AMBER_C)
    add(T(cx0 + 16, 788, "描述符是唯一被允许跨域的治理产物；原始文件只在域内被按需读取。", 10.0, FAINT))

    Card(bx[0], 828, INNER, 160, "治理流水线", "Pipeline · 每一步都在为检索质量付费",
         ["抽取 → 脱敏 → 分块 → 摘要 → 策略标注 → 版本打戳",
          "摘要要写清「适用 / 不适用场景」，否则检索会误召回",
          "产物直接落在接入标准上，连接器无需二次加工"],
         color=AMBER_C, lh=19,
         cplx="异构归一化 · 摘要质量即检索上限").draw()

    # ================================================== ② 域内连接器
    Card(bx[1], 246, INNER, 176, "数据接入标准 + SDK", "spec/ · 契约是唯一事实源",
         ["descriptor.schema · 错误码 · 版本兼容策略",
          "同标准四种表面：HTTP / MCP / CLI / SKILL",
          "注册校验：schema · 幂等 · 版本协商"],
         color=GREEN_C, lh=18.5, footer="同一标准，四种表面").draw()
    chips(bx[1] + 16, 360, ["HTTP", "MCP", "CLI", "SKILL"], GREEN_C, GREEN_BG, fs=9.6, h=22)

    Card(bx[1], 444, INNER, 134, "系统控制代理服务", "Control Plane · 域内常驻",
         ["连接器注册 · 心跳 · 配置下发",
          "凭证托管与轮换 · 限流 · 熔断 · 灰度",
          "把中心侧策略落到本域运行时"],
         color=GREEN_C, lh=17.5, footer="中心不直连数据源，只与该代理对话").draw()

    Card(bx[1], 600, INNER, 140, "数据存储", "Storage · 磁盘 + sqlite3",
         ["目录 + 文件：治理后的可读原文",
          "sqlite3：locator → 路径 / hash / 版本 / 权限位",
          "仅对本域资源访问服务开放"],
         color=GREEN_C, lh=17.5, footer="冷启动零依赖：单机可跑一整条链路").draw()

    Card(bx[1], 762, INNER, 190, "资源访问服务", "Resource Access · 域内唯一取数入口",
         ["按 locator 精确取数 · 范围裁剪 · 字段脱敏",
          "服务端二次鉴权：验签中心签发的 scoped token",
          "每次取数落审计：主体 · 用途 · 资源 · 结果",
          "越权 / 过期 / 越界 → 拒绝并留痕"],
         color=GREEN_C, lh=18,
         cplx="跨域授权：短时效 token + 限定 locator").draw()

    # ================================================== ③ 集中式搜索
    add(rect(bx[2], 246, INNER, 104, 11, WHITE, LINE, 1, shadow=True))
    add(f'<rect x="{bx[2]}" y="258" width="3.5" height="80" rx="1.75" fill="{BLUE_C}"/>')
    add(T(bx[2] + 16, 271, "表面层 Surface", 13.8, INK, "700"))
    add(T(bx[2] + 118, 271, "协议适配 · 无业务判断", 9.8, FAINT))
    mw = 116
    for i, (t, s) in enumerate([("检索 HTTP", "业务流程 / SDK"),
                                ("检索 MCP", "agent / IDE"),
                                ("接入 API", "连接器专用")]):
        mini(bx[2] + 16 + i * (mw + 13), 286, mw, 52, t, s, [], BLUE_C)

    Card(bx[2], 374, INNER, 214, "检索核心 core（唯一实现）", "core · 检索 / 策略 / 组装只写一次",
         ["① 查询理解：意图识别 · 过滤条件抽取 · 改写",
          "② 混合检索：BM25 关键词 + 向量语义 + 结构化过滤",
          "③ 策略裁决：主体 × 资源 × 用途 → 可见集合",
          "④ 上下文包组装：摘要 + 片段/引用 + 出处 + 时效 + 权限"],
         color=BLUE_C, lh=27, rail=True,
         cplx="单点复杂度最高：召回率 × 策略正确性 × 组包忠实度").draw()

    Card(bx[2], 612, INNER, 150, "用户体系与权限管理", "Identity & Policy · 服务端裁决",
         ["租户 · 主体 · 角色 · 应用接入与配额",
          "ABAC：按 source / 字段 / 用途授权，默认拒绝",
          "scoped token 签发：短时效 · 绑定 locator 与操作"],
         color=BLUE_C, lh=18, footer="客户端传来的角色声明一律不可信").draw()

    add(rect(bx[2], 786, INNER, 190, 11, WHITE, LINE, 1, shadow=True))
    add(f'<rect x="{bx[2]}" y="798" width="3.5" height="166" rx="1.75" fill="{BLUE_C}"/>')
    add(T(bx[2] + 16, 809, "存储", 13.8, INK, "700"))
    add(T(bx[2] + 60, 809, "PostgreSQL 权威 · OpenSearch 派生", 9.8, FAINT))
    mini(bx[2] + 16, 824, 181, 96, "PostgreSQL", "权威 · 强一致",
         ["描述符 · 策略 · 租户", "审计 · 配额 · 版本"], BLUE_C)
    mini(bx[2] + 205, 824, 181, 96, "OpenSearch", "派生 · 可重建",
         ["全文倒排 + 向量索引", "按版本重建，不作为真相"], BLUE_C)
    add(f'<line x1="{bx[2] + 16}" y1="936" x2="{bx[2] + 386}" y2="936" stroke="{LINE}"/>')
    add(T(bx[2] + 16, 952, "⚡ 双库一致性：先落 PG 再派生索引；索引损坏可整体重建。", 10.2, WARN, "600"))

    # ================================================== ④ 数据检索与获取
    Card(bx[3], 246, INNER, 124, "Agent 客户端", "LLM agent · SKILL · MCP client",
         ["发现 → 检索 → 取数：由 SKILL 封装调用约定",
          "MCP client 读取能力清单与鉴权信息"],
         color=VIOLET_C, lh=18, footer="").draw()
    chips(bx[3] + 16, 342, ["LLM agent", "SKILL", "MCP"], VIOLET_C, VIOLET_BG, fs=9.6, h=22)

    Card(bx[3], 392, INNER, 112, "传统业务流程", "业务系统 / 数据应用",
         ["HTTP SDK 对接：自建数据链路",
          "批量 / 定时 / 事件驱动同步",
          "与 agent 共用同一套鉴权与策略"],
         color=VIOLET_C, lh=17).draw()

    Card(bx[3], 516, INNER, 168, "上下文包 Context Package", "交给 LLM 的最终输入",
         ["摘要 · 片段或引用（默认最小披露）",
          "出处：source id · locator · version / hash",
          "时效：更新时间 · 过期语义",
          "权限标记：可见范围 · 可回源范围"],
         color=VIOLET_C, lh=18, footer="可直接拼接进 prompt，无需二次加工").draw()

    Card(bx[3], 704, INNER, 248, "原文获取（回源）", "Fetch · 按需取数，不经过中心",
         ["携带 scoped token 调用域内「资源访问服务」",
          "按 locator + 范围取原文，中心不转发字节",
          "越权 / 越界 / 过期 → 拒绝并写审计",
          "回源失败降级：只回引用与摘要，不编造内容"],
         color=VIOLET_C, lh=19,
         cplx="多源异构回源 + 两端审计一致性").draw()
    add(f'<line x1="{bx[3] + 16}" y1="{838}" x2="{bx[3] + 386}" y2="{838}" stroke="{LINE}"/>')
    add(T(bx[3] + 16, 856, "中心只做索引与编排，从不持有可对外分发的原文副本。", 10.1, FAINT))

    # ================================================== 跨域交互箭头
    # 1 治理产物交付：描述符 → 接入标准；文件目录 → 数据存储
    arrow([(462, 670), (500, 670)], GREEN_C, 2.6)
    arrow([(500, 670), (500, 330), (574, 330)], GREEN_C, 2.6)
    arrow([(500, 670), (574, 670)], GREEN_C, 2.6)
    add(T(514, 318, "描述符", 10.2, GREEN_C, "600"))
    add(T(512, 690, "原文目录", 10.2, GREEN_C, "600"))
    tag(500, 730, 1, "交付两份产物", GREEN_C)

    # 2 描述符注册
    arrow([(976, 300), (1088, 300)], GREEN_C, 3.2)
    tag(1032, 274, 2, "描述符注册", GREEN_C)

    # 3 / 4 检索请求与结果
    arrow([(1602, 296), (1490, 296)], BLUE_C, 2.0, dash="6 5")
    tag(1546, 270, 3, "检索 · 鉴权", BLUE_C)
    arrow([(1490, 338), (1602, 338)], BLUE_C, 2.4)
    tag(1546, 366, 4, "结果 · 上下文包", BLUE_C)

    # 6 策略与凭证下发（中心 → 域内）
    arrow([(1088, 690), (1032, 690), (1032, 790), (976, 790)], MUTED, 1.9, dash="5 5")
    tag(1026, 742, 6, "策略 · 凭证", MUTED)

    # 7 审计回流（域内 → 中心）
    arrow([(976, 884), (1088, 884)], MUTED, 1.9, dash="5 5")
    tag(1026, 858, 7, "审计留痕", MUTED)

    # ---- ⑤ 回源通道（长距离，跨界返回）
    add(rect(46, 1018, 1968, 54, 14, "#EEF2F9", "#E1E7F1", 1, dash="2 5"))
    add(T(62, 1050, "跨域回源通道 · 原文不经中心转发", 10.2, MUTED, "600"))
    arrow([(1803, 952), (1803, 1046), (775, 1046), (775, 952)], VIOLET_C, 2.6)
    tag(1290, 1046, 5, "scoped token 直连域内 · 读后即审计", VIOLET_C)

    # 边界上的「不出域」徽章
    add(rect(1016, 404, 32, 132, 8, WHITE, GREEN_BD, 1.2))
    add(f'<g transform="translate(1032,470) rotate(-90)">'
        f'{T(0, 0, "原始数据不出域", 11.4, GREEN_C, "700", "middle", ls="1.2")}</g>')

    # ================================================== 端到端全过程
    add(T(46, 1096, "端到端全过程", 12.5, INK, "700"))
    cw = tw("待确认", 9.8) + 18
    add(rect(128, 1084, cw, 18, 9, "#FFF1E3", "#F5CDA8", 1))
    add(T(128 + cw / 2, 1097, "待确认", 9.8, WARN, "700", "middle"))
    add(T(128 + cw + 14, 1096, "一次检索从采集到回源的完整生命周期：谁产出、谁登记、谁裁决、谁交付原文",
          10.4, MUTED))
    add(T(2014, 1096, "箭头编号 1–7 = 跨域交互", 10.2, FAINT, anchor="end"))

    steps = [
        ("采集", "异构源接入", AMBER_C), ("治理", "归一化与摘要", AMBER_C),
        ("交付", "描述符 + 目录", GREEN_C), ("注册", "校验并入库", GREEN_C),
        ("索引", "双库与版本", BLUE_C), ("检索", "鉴权后召回", BLUE_C),
        ("裁决", "过滤并组包", BLUE_C), ("回源", "按需取数留痕", VIOLET_C),
    ]
    sw_, gap = 190, 64
    for i, (name, cap, color) in enumerate(steps):
        sx = 46 + i * (sw_ + gap)
        add(rect(sx, 1112, sw_, 54, 12, WHITE, "#E3D2B8", 1, dash="5 4"))
        add(f'<rect x="{sx:.1f}" y="1124" width="4" height="30" rx="2" fill="{color}" '
            f'opacity="0.75"/>')
        add(T(sx + 20, 1136, name, 12.2, INK, "700"))
        add(T(sx + 20, 1153, cap, 10.0, MUTED))
        if i < len(steps) - 1:
            add(f'<path d="M{sx + sw_ + 3:.1f},1139 L{sx + sw_ + 12:.1f},1139" stroke="#CBD5E1" '
                f'stroke-width="1.6" marker-end="url(#ar-n)"/>')

    # ================================================== 图例
    ly = 1196
    add(T(46, ly + 4, "图例", 11.2, INK, "700"))

    lx = 90

    def legend_arrow(x, color, w=2.4, dash=None):
        da = f' stroke-dasharray="{dash}"' if dash else ""
        mk = f' marker-end="url(#ar-{COLOR_ID.get(color, "n")})"'
        add(f'<path d="M{x},{ly} L{x + 44},{ly}" stroke="{color}" stroke-width="{w}"{da}{mk}/>')
        return x + 52

    def legend_text(x, text, gap=28):
        add(T(x, ly + 4, text, 10.3, MUTED))
        return x + tw(text, 10.3) + gap

    lx = legend_text(legend_arrow(lx, GREEN_C, 3.2), "唯一跨域出口（描述符）")
    lx = legend_text(legend_arrow(lx, BLUE_C, 2.4), "数据 / 结果流")
    lx = legend_text(legend_arrow(lx, MUTED, 1.9, "5 5"), "控制 / 请求流")

    add(f'<rect x="{lx:.1f}" y="{ly - 9}" width="26" height="18" rx="9" fill="{WARN_BG}" '
        f'stroke="{WARN_BD}"/>')
    add(T(lx + 13, ly + 4, "⚡", 10, WARN, "700", "middle"))
    lx = legend_text(lx + 33, "复杂度热点", gap=26)

    add(f'<line x1="{lx:.1f}" y1="{ly - 9}" x2="{lx:.1f}" y2="{ly + 9}" stroke="#CBD5E1" '
        f'stroke-width="1.2" stroke-dasharray="3 4"/>')
    lx = legend_text(lx + 12, "信任边界", gap=26)

    for color, label in ((AMBER_C, "外部 · 治理"), (GREEN_C, "私有域"),
                         (BLUE_C, "公共域"), (VIOLET_C, "外部 · 消费")):
        add(f'<rect x="{lx:.1f}" y="{ly - 6}" width="12" height="12" rx="3" fill="{color}" '
            f'opacity="0.85"/>')
        add(T(lx + 18, ly + 4, label, 10.3, MUTED))
        lx += 18 + tw(label, 10.3) + 20

    add(T(46, ly + 34, "设计不变量：", 10.3, INK, "700"))
    inv = "原始数据不出域 · 单一核心多表面 · 服务端裁决 · 结果可追溯 · 契约先行 · 最小披露"
    add(T(46 + tw("设计不变量：", 10.3) + 6, ly + 34, inv, 10.3, MUTED))

    if WATERMARK:
        add(f'<g transform="translate({W / 2},{H / 2}) rotate(-24)" opacity="0.075">'
            f'<text x="0" y="0" font-size="150" font-weight="700" fill="{WARN}" '
            f'text-anchor="middle" letter-spacing="14">待确认 · DRAFT</text></g>')

    add(rect(46, 1252, 1968, 38, 10, "#FFF8EF", "#F3D6B4", 1))
    add(T(64, 1276, "待确认", 10.2, WARN, "700"))
    add(f'<line x1="{64 + tw("待确认", 10.2) + 12:.1f}" y1="1262" '
        f'x2="{64 + tw("待确认", 10.2) + 12:.1f}" y2="1280" stroke="#F3D6B4"/>')
    add(T(64 + tw("待确认", 10.2) + 26, 1276,
          "完整的业务流程尚未设计完成：1–7 号跨域交互的方向与载荷、底部端到端链路均为草案，随业务设计推进调整。",
          10.5, "#9A3412"))

    add('</svg>')


def main():
    build()
    sys.stdout.write("\n".join(out))
    sys.stdout.write("\n")
    if warn_count:
        print(f"[warn] {warn_count} 处内容可能溢出卡片", file=sys.stderr)


if __name__ == "__main__":
    main()
