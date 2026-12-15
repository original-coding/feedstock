// Bundle spec/openapi/*.yaml into an OpenAPI 3.0.3 document that oapi-codegen
// v2.4.1 can consume.
//
// oapi-codegen v2.4.1 does not support OpenAPI 3.1 and cannot resolve the
// external JSON Schema files (`../schemas/*.json`) or their `$defs` references
// used by `spec/`.  This deterministic pre-pass converts `const` -> single-value
// `enum`, flattens `$defs` into named components and inlines the shared JSON
// Schema files as components, so the generated Go types still come from the
// pinned oapi-codegen generator.  Only constructs used by `spec/` are handled;
// unknown external dependencies fail loudly instead of being guessed.

import { readFileSync } from 'node:fs';
import { basename, dirname, resolve } from 'node:path';
import YAML from 'yaml';

function camel(name) {
  const parts = String(name)
    .split(/[^A-Za-z0-9]+/)
    .filter(Boolean);
  return parts.map((part) => part[0].toUpperCase() + part.slice(1)).join('');
}

function loadDocument(file) {
  const text = readFileSync(file, 'utf8');
  if (file.endsWith('.yaml') || file.endsWith('.yml')) {
    return YAML.parse(text);
  }
  return JSON.parse(text);
}

function inferType(values) {
  if (!values || values.length === 0) return undefined;
  if (values.every((value) => typeof value === 'string')) return 'string';
  if (values.every((value) => typeof value === 'number' && Number.isInteger(value))) return 'integer';
  if (values.every((value) => typeof value === 'number')) return 'number';
  if (values.every((value) => typeof value === 'boolean')) return 'boolean';
  return undefined;
}

function resolveRefFile(fromFile, ref) {
  const filePart = ref.split('#')[0];
  return resolve(dirname(fromFile), filePart);
}

export function bundleSpec(specPath) {
  const spec = loadDocument(specPath);
  const components = {};
  const processing = new Set();

  const convert = (node, context) => {
    if (Array.isArray(node)) {
      return node.map((item) => convert(item, context));
    }
    if (node === null || typeof node !== 'object') {
      return node;
    }
    if (typeof node.$ref === 'string') {
      const ref = node.$ref;
      if (ref.startsWith('#/$defs/')) {
        const defName = ref.slice('#/$defs/'.length);
        const target = context.defsMap?.[defName];
        if (!target) {
          throw new Error(`cannot resolve ${ref} while bundling ${specPath}`);
        }
        return { $ref: `#/components/schemas/${target}` };
      }
      if (ref.startsWith('#')) {
        return { ...node };
      }
      if (/^https?:/.test(ref)) {
        throw new Error(`remote $ref is not supported: ${ref}`);
      }
      const targetFile = resolveRefFile(context.baseFile, ref);
      const name = registerSchemaFile(targetFile, camel(basename(targetFile).replace(/\.json$/, '')));
      return { $ref: `#/components/schemas/${name}` };
    }

    const out = {};
    for (const [key, value] of Object.entries(node)) {
      // JSON Schema / OpenAPI 3.1 keywords that are not valid or not needed in
      // OpenAPI 3.0; $defs are flattened into components before conversion.
      if (key === '$schema' || key === '$id' || key === 'title' || key === '$defs') {
        continue;
      }
      if (key === 'properties' && value && typeof value === 'object' && !Array.isArray(value)) {
        // Property names are arbitrary; only their values are schemas.
        out.properties = {};
        for (const [propName, propSchema] of Object.entries(value)) {
          out.properties[propName] = convert(propSchema, context);
        }
        continue;
      }
      if (key === 'const') {
        out.enum = [value];
        if (node.type === undefined) {
          const inferred = inferType([value]);
          if (inferred) out.type = inferred;
        }
        continue;
      }
      if (key === 'enum') {
        out.enum = value;
        if (node.type === undefined) {
          const inferred = inferType(value);
          if (inferred) out.type = inferred;
        }
        continue;
      }
      if (key === 'type' && Array.isArray(value)) {
        const nonNull = value.filter((entry) => entry !== 'null');
        if (nonNull.length === 1) out.type = nonNull[0];
        else out.type = nonNull;
        if (nonNull.length !== value.length) out.nullable = true;
        continue;
      }
      out[key] = convert(value, context);
    }
    return out;
  };

  const registerSchemaFile = (file, preferredName) => {
    const existingName = Object.keys(components).find(
      (name) => components[name] && components[name].__sourceFile === file,
    );
    if (existingName) return existingName;
    let name = preferredName;
    if (components[name] && components[name].__sourceFile !== file) {
      name = `${name}Schema`;
    }
    if (processing.has(file)) {
      return name;
    }
    processing.add(file);

    const schema = loadDocument(file);
    const defs = schema.$defs || {};
    const defsMap = {};
    for (const defName of Object.keys(defs)) {
      defsMap[defName] = `${name}${camel(defName)}`;
    }
    const context = { baseFile: file, defsMap };
    for (const [defName, defSchema] of Object.entries(defs)) {
      components[defsMap[defName]] = {
        ...convert(defSchema, context),
        __sourceFile: file,
      };
    }
    components[name] = { ...convert(schema, context), __sourceFile: file };
    processing.delete(file);
    return name;
  };

  const oldSchemas = spec.components?.schemas || {};
  for (const [name, schema] of Object.entries(oldSchemas)) {
    const isExternalRef =
      schema &&
      typeof schema === 'object' &&
      typeof schema.$ref === 'string' &&
      !schema.$ref.startsWith('#');
    if (isExternalRef && Object.keys(schema).length === 1) {
      const targetFile = resolveRefFile(specPath, schema.$ref);
      registerSchemaFile(targetFile, name);
    } else {
      components[name] = convert(schema, { baseFile: specPath, defsMap: {} });
    }
  }

  const newComponents = {};
  if (spec.components) {
    for (const [key, value] of Object.entries(spec.components)) {
      if (key === 'schemas') continue;
      newComponents[key] = convert(value, { baseFile: specPath, defsMap: {} });
    }
  }
  newComponents.schemas = components;

  const result = {};
  for (const [key, value] of Object.entries(spec)) {
    if (key === 'openapi') result.openapi = '3.0.3';
    else if (key === 'components') result.components = newComponents;
    else result[key] = convert(value, { baseFile: specPath, defsMap: {} });
  }

  // Strip bookkeeping fields and verify every generated $ref is component-local.
  const clean = (node) => {
    if (Array.isArray(node)) return node.map(clean);
    if (node === null || typeof node !== 'object') return node;
    const out = {};
    for (const [key, value] of Object.entries(node)) {
      if (key === '__sourceFile') continue;
      if (key === '$ref' && typeof value === 'string' && !value.startsWith('#/components/')) {
        throw new Error(`unexpected unresolved $ref after bundling: ${value}`);
      }
      out[key] = clean(value);
    }
    return out;
  };
  return clean(result);
}
