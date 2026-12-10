export const meta = {
  apiVersion: 1,
  key: "kvv-tool-schema",
  name: { en: "KVV tool schema compatibility", zh: "KVV 工具 Schema 兼容" },
  description: {
    en: "Rejects tool schemas with nonterminating required recursion",
    zh: "拒绝包含不可终止必需递归的工具 Schema",
  },
  version: "1.0.0",
  author: { name: "SurData" },
};

const isSchemaObject = (value) => value !== null && typeof value === "object" && !Array.isArray(value);
const list = (value) => Array.isArray(value) ? value : [];
const own = (object, key) => object != null && Object.prototype.hasOwnProperty.call(object, key);

function resolveLocalRef(root, ref) {
  if (typeof ref !== "string" || !ref.startsWith("#")) return undefined;
  let pointer;
  try {
    pointer = decodeURIComponent(ref.slice(1));
  } catch {
    return undefined;
  }
  if (!pointer) return root;
  if (!pointer.startsWith("/")) return undefined;
  let value = root;
  for (const segment of pointer.slice(1).split("/")) {
    const key = segment.replace(/~1/g, "/").replace(/~0/g, "~");
    if (!own(value, key)) return undefined;
    value = value[key];
  }
  return value;
}

function understandsRecursion(root) {
  if (!isSchemaObject(root)) return true;

  const nodes = new Map([[root, {}]]);
  for (const [schema, node] of nodes) {
    const properties = isSchemaObject(schema.properties) ? schema.properties : {};
    const ref = resolveLocalRef(root, schema.$ref);
    const allOf = list(schema.allOf);
    const required = list(schema.required).map((key) => own(properties, key) ? properties[key] : undefined);
    node.mandatory = [ref, ...required, ...allOf];
    if (schema.minItems > 0) {
      const prefix = list(schema.prefixItems);
      node.mandatory.push(...prefix.slice(0, schema.minItems));
      if (schema.minItems > prefix.length) node.mandatory.push(schema.items);
    }
    node.exposed = [ref, ...allOf, ...Object.values(properties), ...list(schema.prefixItems),
      schema.items, schema.additionalProperties];
    node.alternatives = [list(schema.anyOf), list(schema.oneOf)].filter((group) => group.length > 0);
    for (const child of [...node.mandatory, ...node.exposed, ...node.alternatives.flat()]) {
      if (isSchemaObject(child) && !nodes.has(child)) nodes.set(child, {});
    }
  }

  // Establish which schemas have a terminating path before following optional branches.
  const finite = new Set();
  const canEnd = (schema) => !nodes.has(schema) || finite.has(schema);
  let changed;
  do {
    changed = false;
    for (const [schema, node] of nodes) {
      if (!finite.has(schema) && node.mandatory.every(canEnd)
          && node.alternatives.every((group) => group.some(canEnd))) {
        finite.add(schema);
        changed = true;
      }
    }
  } while (changed);

  // Optional properties are still exposed to the generator. A productive cycle
  // can be followed, provided every exposed branch has a finite instance.
  do {
    changed = false;
    for (const schema of finite) {
      const node = nodes.get(schema);
      if (!node.exposed.every(canEnd) || !node.alternatives.every((group) => group.some(canEnd))) {
        finite.delete(schema);
        changed = true;
      }
    }
  } while (changed);

  return finite.has(root);
}

export function egress(ctx, req) {
  if (ctx.format !== "openai") return { action: "continue" };
  for (const tool of list(req.body.tools)) {
    if (tool?.type === "function" && !understandsRecursion(tool.function?.parameters)) {
      return {
        action: "reject",
        code: "kvv.schema.recursion",
        message: "Tool parameters contain nonterminating required recursion",
      };
    }
  }
  return { action: "continue" };
}
