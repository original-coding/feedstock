-- T07 A5：审批/拒绝请求中的可选 reason 仅保存在授权记录（decision_reason），
-- 不写入 audit_events.reason（审计 reason 固定为机器可读码 ok / rejected）。
ALTER TABLE grants ADD COLUMN IF NOT EXISTS decision_reason text;
