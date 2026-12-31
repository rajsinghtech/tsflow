import { parse as parseJsonc, printParseErrorCode, type ParseError } from "jsonc-parser";
import {
  type AccessEdgeMeta,
  type AclRule,
  type EdgeType,
  type GraphEdge,
  type GraphNode,
  type NodeType,
  type ParseResult,
  type PolicyWarning,
  type RuleRef,
  type SshRule,
  type TailnetPolicy
} from "./types";

const IPV4 = /^(25[0-5]|2[0-4]\d|1?\d?\d)(\.(25[0-5]|2[0-4]\d|1?\d?\d)){3}$/;
const IPV6_GROUP = /^[0-9a-fA-F]{1,4}$/;

function isIpv6(value: string): boolean {
	const raw = value.replace(/^\[|\]$/g, "");
	if (!raw || raw.includes(".") || raw.split("::").length > 2) return false;
	const parts = raw.split("::");
	const left = parts[0] ? parts[0].split(":") : [];
	const right = parts.length === 2 && parts[1] ? parts[1].split(":") : [];
	if (![...left, ...right].every((group) => IPV6_GROUP.test(group))) return false;
	const groupCount = left.length + right.length;
	return parts.length === 2 ? groupCount < 8 : groupCount === 8;
}

function isIp(value: string): boolean {
	return IPV4.test(value) || isIpv6(value);
}

function isCidr(value: string): boolean {
	const slash = value.lastIndexOf("/");
	if (slash <= 0 || slash === value.length - 1 || value.indexOf("/") !== slash) {
		return false;
	}
	const ip = value.slice(0, slash);
	const mask = value.slice(slash + 1);
	const n = Number(mask);
	const maxMask = isIpv6(ip) ? 128 : 32;
	return /^\d+$/.test(mask) && Number.isInteger(n) && n >= 0 && n <= maxMask && isIp(ip);
}

function dedupePush(list: string[], value: string): void {
  if (!list.includes(value)) {
    list.push(value);
  }
}

interface NormalizeContext {
  hosts: Set<string>;
}

function normalizeNodeType(raw: string, ctx: NormalizeContext): NodeType {
  if (raw === "*") return "wildcard";
  if (raw.startsWith("group:")) return "group";
  if (raw.startsWith("tag:")) return "tag";
  if (raw.startsWith("autogroup:")) return "autogroup";
  if (raw.startsWith("ipset:")) return "ipset";
  if (raw.startsWith("svc:")) return "service";
  if (ctx.hosts.has(raw)) return "host";
  if (raw.startsWith("host:") && ctx.hosts.has(raw.slice(5))) return "host";
  if (isCidr(raw)) return "cidr";
  if (isIp(raw)) return "ip";
  if (raw.includes("@") || raw.startsWith("user:") || raw.startsWith("@")) return "user";
  return "unknown";
}

function parseAclDst(raw: string): { selector: string; ports: string[] | undefined } {
	if (raw.startsWith("[") && raw.includes("]:")) {
		const close = raw.indexOf("]:");
		const selector = close > 1 ? raw.slice(1, close) : raw;
		const portSpec = close > 1 ? raw.slice(close + 2) : "";
		if (close > 1 && isValidPortSpecList(portSpec)) {
			return { selector, ports: portSpec.split(",") };
		}
		// Preserve the endpoint selector while retaining an impossible port so
		// malformed bracketed IPv6 destinations cannot match as unrestricted
		// traffic.
		if (close > 1 && isIpv6(selector)) {
			return { selector, ports: ["__invalid__"] };
		}
		if (close > 1) {
			return { selector, ports: ["__invalid__"] };
		}
	}
	// An unadorned IP/CIDR is a selector, not an IPv6 selector with a port
	// suffix. Bracket notation is required when an IPv6 port is specified.
	if (isIp(raw) || isCidr(raw)) {
		return { selector: raw, ports: undefined };
	}
	const lastColon = raw.lastIndexOf(":");
  if (lastColon <= 0 || raw.startsWith("svc:")) {
    return { selector: raw, ports: undefined };
  }
  const left = raw.slice(0, lastColon);
  const right = raw.slice(lastColon + 1);
	if (!isValidPortSpecList(right)) {
		return { selector: raw, ports: undefined };
	}
	return { selector: left, ports: right.split(",") };
}

function isValidPortSpec(value: string): boolean {
	if (value === "*") return true;
	const range = value.split("-");
	if (range.length > 2 || !range.every((part) => /^\d+$/.test(part))) return false;
	const start = Number(range[0]);
	const end = range.length === 2 ? Number(range[1]) : start;
	return start >= 1 && start <= 65535 && end >= start && end <= 65535;
}

function isValidPortSpecList(value: string): boolean {
	return value.split(",").length > 0 && value.split(",").every(isValidPortSpec);
}

class Builder {
  nodes = new Map<string, GraphNode>();
  edges: GraphEdge[] = [];
  warnings: PolicyWarning[] = [];
  nodeIdsBySelector: Record<string, string[]> = {};
  edgeSeq = 0;

  constructor(private readonly ctx: NormalizeContext) {}

  addWarning(warning: PolicyWarning): void {
    this.warnings.push(warning);
  }

  addNode(selector: string): string {
    const id = selector;
    if (!this.nodes.has(id)) {
      this.nodes.set(id, {
        id,
        type: normalizeNodeType(selector, this.ctx),
        label: selector,
        rawSelector: selector
      });
      this.nodeIdsBySelector[selector] = this.nodeIdsBySelector[selector] ?? [];
      dedupePush(this.nodeIdsBySelector[selector], id);
    }
    return id;
  }

  addEdge(type: EdgeType, source: string, target: string, meta?: AccessEdgeMeta | Record<string, unknown>): void {
    this.edges.push({
      id: `${type}:${this.edgeSeq++}`,
      type,
      source,
      target,
      meta
    });
  }

  build(): ParseResult["graph"] {
    return {
      nodes: Array.from(this.nodes.values()),
      edges: this.edges,
      nodeIdsBySelector: this.nodeIdsBySelector,
      warnings: this.warnings
    };
  }
}

function ensureArray(value: unknown): string[] {
	return Array.isArray(value)
		? value
				.filter((item): item is string => typeof item === "string")
				.map((item) => item.trim())
				.filter(Boolean)
		: [];
}

function addAccessEdges(
  builder: Builder,
  kind: "grants" | "acls" | "ssh",
  index: number,
  srcRaw: string[],
  dstRaw: string[],
  baseMeta: Omit<AccessEdgeMeta, "ruleRef">
): void {
  const ruleRef: RuleRef = { section: kind, index };
  const edgeTypeBySection: Record<"grants" | "acls" | "ssh", EdgeType> = {
    grants: "grant",
    acls: "acl",
    ssh: "ssh"
  };
  for (const src of srcRaw) {
    for (const dst of dstRaw) {
      const s = builder.addNode(src);
      const t = builder.addNode(dst);
      builder.addEdge(edgeTypeBySection[kind], s, t, {
        ...baseMeta,
        ruleRef
      });
    }
  }
}

function parseAcls(builder: Builder, policy: TailnetPolicy): void {
  const rules = policy.acls ?? [];
  rules.forEach((rule: AclRule, index) => {
    const src = ensureArray(rule.src ?? rule.users);
    const srcPosture = ensureArray(rule.srcPosture);

    ensureArray(rule.dst ?? rule.ports).forEach((raw, dstIndex) => {
      const parsed = parseAclDst(raw);
      if (parsed.selector.startsWith("svc:")) {
        builder.addWarning({
          code: "UNSUPPORTED_SELECTOR_FOR_RULE",
          message: "svc: selectors are only supported in grant destinations",
          path: `acls[${index}].dst[${dstIndex}]`,
          ruleRef: { section: "acls", index }
        });
      }

      // Port qualifiers belong to the individual destination expression.
      // Keeping one accumulator for the whole rule would make every emitted
      // edge accept every port mentioned by any other destination.
      addAccessEdges(builder, "acls", index, src, [parsed.selector], {
        action: rule.action,
        proto: typeof rule.proto === "number" ? String(rule.proto) : rule.proto,
        ports: parsed.ports,
        ...(srcPosture.length ? { srcPosture } : {})
      });
    });
  });
}

function parseGrants(builder: Builder, policy: TailnetPolicy): void {
  const rules = policy.grants ?? [];
  rules.forEach((rule, index) => {
    addAccessEdges(builder, "grants", index, ensureArray(rule.src), ensureArray(rule.dst), {
      ip: ensureArray(rule.ip),
      app: rule.app,
      via: ensureArray(rule.via),
      srcPosture: ensureArray(rule.srcPosture)
    });
  });
}

function parseSsh(builder: Builder, policy: TailnetPolicy): void {
  const rules = policy.ssh ?? [];
  rules.forEach((rule: SshRule, index) => {
    ensureArray(rule.dst).forEach((d, dstIndex) => {
      if (d === "*") {
        builder.addWarning({
          code: "SSH_DST_WILDCARD",
          message: "SSH dst cannot be wildcard '*'.",
          path: `ssh[${index}].dst[${dstIndex}]`,
          ruleRef: { section: "ssh", index }
        });
      }
      if (d.startsWith("svc:")) {
        builder.addWarning({
          code: "UNSUPPORTED_SELECTOR_FOR_RULE",
          message: "svc: selectors are not valid SSH destinations",
          path: `ssh[${index}].dst[${dstIndex}]`,
          ruleRef: { section: "ssh", index }
        });
      }
    });

    addAccessEdges(builder, "ssh", index, ensureArray(rule.src), ensureArray(rule.dst), {
      action: rule.action,
      sshUsers: ensureArray(rule.users),
      checkPeriod: rule.checkPeriod,
      acceptEnv: ensureArray(rule.acceptEnv),
      srcPosture: ensureArray(rule.srcPosture)
    });
  });
}

function parseRelations(builder: Builder, policy: TailnetPolicy): void {
  for (const [groupName, members] of Object.entries(policy.groups ?? {})) {
    const groupId = builder.addNode(groupName);
    for (const member of ensureArray(members)) {
      const memberId = builder.addNode(member);
      builder.addEdge("member-of", groupId, memberId);
    }
  }

  for (const [tag, owners] of Object.entries(policy.tagOwners ?? {})) {
    const tagId = builder.addNode(tag);
    for (const owner of ensureArray(owners)) {
      const ownerId = builder.addNode(owner);
      builder.addEdge("owns-tag", ownerId, tagId);
    }
  }

  for (const [host, ipOrCidr] of Object.entries(policy.hosts ?? {})) {
    const hostId = builder.addNode(host);
    const targetId = builder.addNode(ipOrCidr);
    builder.addEdge("resolves-to", hostId, targetId);
  }

  for (const [ipset, members] of Object.entries(policy.ipsets ?? {})) {
    const ipsetId = builder.addNode(ipset);
    for (const member of ensureArray(members)) {
      const memberId = builder.addNode(member);
      builder.addEdge("contains", ipsetId, memberId);
    }
  }
}

const POLICY_KEYS = ["groups", "hosts", "tagOwners", "ipsets", "grants", "acls", "ssh", "defaultSrcPosture"];
const RULE_KEYS = ["src", "dst", "ip", "app", "srcPosture", "via", "action", "proto", "users", "ports", "checkPeriod", "acceptEnv"];

// Tailscale reads policy keys case-insensitively, so "ACLs" is "acls".
function canonicalKeys<T>(value: T, keys: string[]): T {
  if (!value || typeof value !== "object" || Array.isArray(value)) return value;
  const out: Record<string, unknown> = {};
  for (const [key, entry] of Object.entries(value)) {
    out[keys.find((known) => known.toLowerCase() === key.toLowerCase()) ?? key] = entry;
  }
  return out as T;
}

function canonicalPolicy(raw: TailnetPolicy): TailnetPolicy {
  const policy = canonicalKeys(raw, POLICY_KEYS);
  for (const section of ["grants", "acls", "ssh"] as const) {
    const rules = policy[section] as object[] | undefined;
    if (Array.isArray(rules)) (policy as Record<string, unknown>)[section] = rules.map((rule) => canonicalKeys(rule, RULE_KEYS));
  }
  return policy;
}

function listMap(value: Record<string, string[]> | undefined): Record<string, string[]> {
  return Object.fromEntries(Object.entries(value ?? {}).map(([name, list]) => [name, ensureArray(list)]));
}

export function parsePolicyText(policyText: string): ParseResult {
  const parseErrors: ParseError[] = [];
  const raw = parseJsonc(policyText, parseErrors, {
    allowTrailingComma: true,
    disallowComments: false
  }) as TailnetPolicy | undefined;

  if (parseErrors.length > 0 || !raw || typeof raw !== "object" || Array.isArray(raw)) {
    const errors = parseErrors.length
      ? parseErrors.map((err) => `${printParseErrorCode(err.error)} at offset ${err.offset}`)
      : ["Policy must be a JSON object."];
    return {
      graph: {
        nodes: [],
        edges: [],
        nodeIdsBySelector: {},
        warnings: []
      },
      errors
    };
  }

  const parsed = canonicalPolicy(raw);
  const ctx: NormalizeContext = {
    hosts: new Set(Object.keys(parsed.hosts ?? {}))
  };
  const builder = new Builder(ctx);

  parseRelations(builder, parsed);
  parseGrants(builder, parsed);
  parseAcls(builder, parsed);
  parseSsh(builder, parsed);

  return {
    graph: {
      ...builder.build(),
      definitions: {
        groups: listMap(parsed.groups),
        hosts: Object.fromEntries(Object.entries(parsed.hosts ?? {}).map(([name, value]) => [name, String(value).trim()])),
        ipsets: listMap(parsed.ipsets),
        defaultSrcPosture: ensureArray(parsed.defaultSrcPosture),
        defaultAllowAll: !("acls" in parsed) && !("grants" in parsed)
      }
    },
    errors: []
  };
}
