// Typed JSON Schema (2020-12 subset used by spec/mcp/tools.json), UUID/date-time
// normalization and output projection helpers for the connector-hosted MCP surface.

export interface JsonSchema {
  $schema?: string;
  type?: string;
  properties?: Record<string, JsonSchema>;
  required?: string[];
  additionalProperties?: boolean;
  enum?: unknown[];
  const?: unknown;
  pattern?: string;
  minLength?: number;
  maxLength?: number;
  minimum?: number;
  maximum?: number;
  minItems?: number;
  maxItems?: number;
  items?: JsonSchema;
  format?: string;
  description?: string;
  title?: string;
  default?: unknown;
}

export interface ToolDefinition {
  name: string;
  title: string;
  description: string;
  inputSchema: JsonSchema;
  outputSchema: JsonSchema;
  annotations: Record<string, unknown>;
}

export interface ValidationIssue {
  field: string;
  reason: string;
}

export const UUID_ARG_PATTERN = /^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$/;
const ZERO_UUID = '00000000-0000-0000-0000-000000000000';

// RFC 3339 with 1..9 fractional digits and Z or ±HH:MM offset.
const RFC3339_PATTERN =
  /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?(Z|([+-])(\d{2}):(\d{2}))$/;

/** Validate a UUID (8-4-4-4-12 hex) and normalize to lowercase. Zero UUID is rejected. */
export function normalizeUuid(raw: string): string | undefined {
  if (!UUID_ARG_PATTERN.test(raw)) return undefined;
  const lower = raw.toLowerCase();
  if (isZeroUuid(lower)) return undefined;
  return lower;
}

export function isZeroUuid(lower: string): boolean {
  return lower === ZERO_UUID;
}

function daysInMonth(year: number, month: number): number {
  if (month === 2) {
    const leap = (year % 4 === 0 && year % 100 !== 0) || year % 400 === 0;
    return leap ? 29 : 28;
  }
  return [4, 6, 9, 11].includes(month) ? 30 : 31;
}

function pad(value: number, width: number): string {
  return String(value).padStart(width, '0');
}

interface ParsedRfc3339 {
  epochSeconds: number;
  fraction: string;
}

function parseRfc3339(raw: string): ParsedRfc3339 | undefined {
  const match = RFC3339_PATTERN.exec(raw);
  if (!match) return undefined;
  const year = Number(match[1]);
  const month = Number(match[2]);
  const day = Number(match[3]);
  const hour = Number(match[4]);
  const minute = Number(match[5]);
  const second = Number(match[6]);
  const fraction = match[7] ?? '';
  if (month < 1 || month > 12) return undefined;
  if (day < 1 || day > daysInMonth(year, month)) return undefined;
  if (hour > 23 || minute > 59 || second > 59) return undefined;
  let offsetMinutes = 0;
  if (match[8] !== 'Z') {
    const offsetHour = Number(match[10]);
    const offsetMinute = Number(match[11]);
    if (offsetHour > 23 || offsetMinute > 59) return undefined;
    offsetMinutes = (offsetHour * 60 + offsetMinute) * (match[9] === '-' ? -1 : 1);
  }
  // Build the local timestamp without the Date.UTC year 0..99 quirk, then subtract the offset.
  const local = new Date(0);
  local.setUTCFullYear(year, month - 1, day);
  local.setUTCHours(hour, minute, second, 0);
  const epochSeconds = (local.getTime() - offsetMinutes * 60_000) / 1000;
  return { epochSeconds, fraction };
}

/**
 * Parse and normalize an RFC 3339 timestamp to UTC (`Z`), preserving fractional
 * seconds up to nanoseconds and trimming trailing fractional zeros. Invalid calendar
 * dates, offsets and shapes return undefined.
 */
export function normalizeDateTime(raw: string): string | undefined {
  const parsed = parseRfc3339(raw);
  if (parsed === undefined) return undefined;
  const utc = new Date(parsed.epochSeconds * 1000);
  const trimmedFraction = parsed.fraction.replace(/0+$/, '');
  return (
    `${pad(utc.getUTCFullYear(), 4)}-${pad(utc.getUTCMonth() + 1, 2)}-${pad(utc.getUTCDate(), 2)}` +
    `T${pad(utc.getUTCHours(), 2)}:${pad(utc.getUTCMinutes(), 2)}:${pad(utc.getUTCSeconds(), 2)}` +
    `${trimmedFraction.length > 0 ? `.${trimmedFraction}` : ''}Z`
  );
}

/** Epoch nanoseconds for exact RFC 3339 comparisons (e.g. updated_from <= updated_to). */
export function rfc3339EpochNanos(raw: string): bigint | undefined {
  const parsed = parseRfc3339(raw);
  if (parsed === undefined) return undefined;
  const nanos = BigInt((parsed.fraction + '000000000').slice(0, 9));
  return BigInt(parsed.epochSeconds) * 1_000_000_000n + nanos;
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return typeof value === 'object' && value !== null && !Array.isArray(value);
}

function codePointLength(value: string): number {
  let count = 0;
  for (const _ of value) count += 1;
  return count;
}

function joinField(parent: string, child: string): string {
  return parent === '' ? child : `${parent}.${child}`;
}

function compactJson(value: unknown): string {
  try {
    return JSON.stringify(value);
  } catch {
    return '';
  }
}

function valuesEqual(a: unknown, b: unknown): boolean {
  if (typeof a === 'number' && typeof b === 'number') return a === b;
  if (Array.isArray(a) && Array.isArray(b)) {
    return a.length === b.length && a.every((item, index) => valuesEqual(item, b[index]));
  }
  if (isPlainObject(a) && isPlainObject(b)) {
    const keys = Object.keys(a);
    if (keys.length !== Object.keys(b).length) return false;
    return keys.every((key) => key in b && valuesEqual(a[key], b[key]));
  }
  return a === b;
}

/** Accept JSON integers and integer-valued numbers (e.g. 1.0, 1e2); reject unsafe integers. */
function parseJsonInteger(value: unknown): number | undefined {
  if (typeof value !== 'number' || !Number.isFinite(value)) return undefined;
  if (!Number.isInteger(value)) return undefined;
  if (!Number.isSafeInteger(value)) return undefined;
  return value;
}

function patternReason(format: string | undefined): string {
  if (format === 'uuid') return 'invalid UUID';
  if (format === 'date-time') return 'invalid date-time';
  return 'does not match the required pattern';
}

function validateString(schema: JsonSchema, value: string, field: string, issues: ValidationIssue[]): void {
  const length = codePointLength(value);
  if (schema.minLength !== undefined && length < schema.minLength) {
    issues.push({ field, reason: `must be at least ${schema.minLength} characters` });
  }
  if (schema.maxLength !== undefined && length > schema.maxLength) {
    issues.push({ field, reason: `must be at most ${schema.maxLength} characters` });
  }
  let matched = true;
  if (schema.pattern !== undefined && !new RegExp(schema.pattern).test(value)) {
    matched = false;
    issues.push({ field, reason: patternReason(schema.format) });
  } else if (schema.format === 'uuid' && !UUID_ARG_PATTERN.test(value)) {
    matched = false;
    issues.push({ field, reason: 'invalid UUID' });
  }
  if (matched && schema.format === 'date-time' && normalizeDateTime(value) === undefined) {
    issues.push({ field, reason: 'invalid date-time' });
  }
}

function validateEnumConst(schema: JsonSchema, value: unknown, field: string, issues: ValidationIssue[]): void {
  if (schema.const !== undefined && !valuesEqual(value, schema.const)) {
    issues.push({ field, reason: `must equal ${compactJson(schema.const)}` });
  }
  if (schema.enum !== undefined && schema.enum.length > 0) {
    if (!schema.enum.some((entry) => valuesEqual(value, entry))) {
      issues.push({ field, reason: `must be one of ${compactJson(schema.enum)}` });
    }
  }
}

function validateValue(schema: JsonSchema, value: unknown, field: string, issues: ValidationIssue[]): void {
  switch (schema.type) {
    case 'object': {
      if (!isPlainObject(value)) {
        issues.push({ field, reason: 'must be an object' });
        return;
      }
      for (const required of schema.required ?? []) {
        if (!(required in value)) issues.push({ field: joinField(field, required), reason: 'required' });
      }
      const properties = schema.properties ?? {};
      for (const key of Object.keys(value).sort()) {
        const child = properties[key];
        if (child !== undefined) {
          validateValue(child, value[key], joinField(field, key), issues);
        } else if (schema.additionalProperties === false) {
          issues.push({ field: joinField(field, key), reason: 'unknown argument' });
        }
      }
      break;
    }
    case 'array': {
      if (!Array.isArray(value)) {
        issues.push({ field, reason: 'must be an array' });
        return;
      }
      if (schema.minItems !== undefined && value.length < schema.minItems) {
        issues.push({ field, reason: `must contain at least ${schema.minItems} items` });
      }
      if (schema.maxItems !== undefined && value.length > schema.maxItems) {
        issues.push({ field, reason: `must contain at most ${schema.maxItems} items` });
      }
      if (schema.items !== undefined) {
        value.forEach((item, index) => validateValue(schema.items as JsonSchema, item, `${field}[${index}]`, issues));
      }
      break;
    }
    case 'string': {
      if (typeof value !== 'string') {
        issues.push({ field, reason: 'must be a string' });
        return;
      }
      validateString(schema, value, field, issues);
      break;
    }
    case 'integer': {
      const parsed = parseJsonInteger(value);
      if (parsed === undefined) {
        issues.push({ field, reason: 'must be an integer' });
        return;
      }
      if (schema.minimum !== undefined && parsed < schema.minimum) {
        issues.push({ field, reason: `must be >= ${schema.minimum}` });
      }
      if (schema.maximum !== undefined && parsed > schema.maximum) {
        issues.push({ field, reason: `must be <= ${schema.maximum}` });
      }
      break;
    }
    case 'number': {
      if (typeof value !== 'number' || !Number.isFinite(value)) {
        issues.push({ field, reason: 'must be a number' });
        return;
      }
      break;
    }
    case 'boolean': {
      if (typeof value !== 'boolean') {
        issues.push({ field, reason: 'must be a boolean' });
        return;
      }
      break;
    }
    default:
      break;
  }
  validateEnumConst(schema, value, field, issues);
}

/** Validate a decoded JSON value against the schema subset; returns issues in deterministic order. */
export function validateSchemaValue(schema: JsonSchema, value: unknown): ValidationIssue[] {
  const issues: ValidationIssue[] = [];
  validateValue(schema, value, '', issues);
  return issues;
}

/** Render `invalid arguments: <field>: <reason>[; ...]` (field omitted when empty). */
export function formatValidationIssues(issues: ValidationIssue[]): string {
  return `invalid arguments: ${issues.map((issue) => (issue.field === '' ? issue.reason : `${issue.field}: ${issue.reason}`)).join('; ')}`;
}

export class SchemaProjectionError extends Error {
  constructor() {
    super('value does not match the schema shape');
    this.name = 'SchemaProjectionError';
  }
}

/**
 * Project a decoded value onto the schema-declared fields (recursively), dropping any
 * extra fields returned by the center. Missing fields stay missing so output validation
 * can detect them.
 */
export function projectToSchema(schema: JsonSchema, value: unknown): unknown {
  switch (schema.type) {
    case 'object': {
      if (!isPlainObject(value)) throw new SchemaProjectionError();
      const out: Record<string, unknown> = {};
      for (const [key, child] of Object.entries(schema.properties ?? {})) {
        if (key in value) out[key] = projectToSchema(child, value[key]);
      }
      return out;
    }
    case 'array': {
      if (!Array.isArray(value)) throw new SchemaProjectionError();
      if (schema.items === undefined) throw new SchemaProjectionError();
      const items = schema.items;
      return value.map((item) => projectToSchema(items, item));
    }
    default:
      return value;
  }
}
