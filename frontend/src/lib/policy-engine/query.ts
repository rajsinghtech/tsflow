import {
  INTERNET_SET,
  TAILNET_SET,
  intersectSets,
  parseIpRange,
  setContains,
  setCovers,
  setsOverlap,
  type IpSet
} from "./ip-set";
import {
  PolicyModel,
  serviceSelector,
  allOf,
  anyOf,
  makeEndpoint,
  unknown,
  verdict,
  type Directory,
  type DirectoryDevice,
  type Endpoint,
  type Selector,
  type Side,
  type Verdict
} from "./selectors";
import {
  type AccessEdgeKind,
  type AccessEdgeMeta,
  type AccessMatch,
  type GraphEdge,
  type PolicyGraph,
  type QueryFilters,
  type QueryResult,
  type UnevaluatedSelector
} from "./types";

const ACCESS_TYPES: AccessEdgeKind[] = ["grant", "acl", "ssh"];

function asAccessType(type: string): AccessEdgeKind | null {
  return ACCESS_TYPES.includes(type as AccessEdgeKind) ? (type as AccessEdgeKind) : null;
}

function filterAccessEdges(edges: GraphEdge[], filters?: QueryFilters): GraphEdge[] {
  const allowed = new Set(filters?.includeEdgeKinds ?? ACCESS_TYPES);
  return edges.filter((edge) => {
    const accessType = asAccessType(edge.type);
    return accessType !== null && allowed.has(accessType);
  });
}

/**
 * What a query asks about.
 * - endpoints: concrete devices, services or hosts.
 * - addresses: a range of addresses and the known endpoints inside it.
 * - users: every user a group or autogroup stands for.
 * - opaque: only the selector itself is understood.
 */
type Subject =
  | { kind: "endpoints"; endpoints: Endpoint[]; addressesKnown: boolean }
  | { kind: "addresses"; set: IpSet; endpoints: Endpoint[]; inventoryKnown: boolean }
  | { kind: "users"; selector: Selector; members: string[] | null; endpoints: Endpoint[]; addressesKnown: boolean }
  | { kind: "opaque"; selector: Selector }
  | { kind: "unresolved"; reason: string };

interface Coverage {
  verdict: Verdict;
  /** The selector reaches only part of the subject. */
  some?: boolean;
}

const NO_INVENTORY = "the device list is unavailable";

function isUserSelector(selector: Selector): boolean {
  return ["user", "group", "unknown-group", "member", "role", "shared"].includes(selector.kind);
}

function isIdentitySelector(selector: Selector): boolean {
  return isUserSelector(selector) || ["tag", "tagged", "self", "service"].includes(selector.kind);
}

function selectorSet(selector: Selector): IpSet | null {
  if (selector.kind === "address") return selector.set;
  return selector.kind === "internet" ? INTERNET_SET : null;
}

function deviceEndpoint(d: DirectoryDevice): Endpoint {
  return makeEndpoint({ tags: d.tags, user: d.user, ips: d.addresses, external: d.isExternal });
}

function inventory(directory: Directory): Endpoint[] {
  const devices = (directory.devices ?? []).map(deviceEndpoint);
  const services = (directory.services ?? []).map((s) => makeEndpoint({ tags: s.tags, ips: s.addrs, service: serviceSelector(s.name) }));
  return [...devices, ...services];
}

function findNamed(directory: Directory, name: string): Endpoint[] {
  const wanted = name.toLowerCase();
  const devices = directory.devices ?? [];
  const exact = devices.filter((d) => d.id === name || d.name?.toLowerCase() === wanted);
  const found = exact.length
    ? exact
    : devices.filter((d) => d.name?.split(".")[0].toLowerCase() === wanted || d.hostname?.toLowerCase() === wanted);
  return found.map(deviceEndpoint);
}

function buildSubject(model: PolicyModel, raw: string, inGraph: boolean): Subject | null {
  const { directory } = model;
  const inventoryKnown = directory.devices !== undefined;
  const all = inventory(directory);
  let selector = model.selector(raw);
  if (selector.kind === "unsupported") {
    const range = parseIpRange(raw);
    if (range) selector = { kind: "address", set: [range] };
  }

  switch (selector.kind) {
    case "user": {
      const owned = all.filter((e) => e.user === selector.login);
      const identity = makeEndpoint({ user: selector.login });
      identity.external = owned.length ? owned.every((e) => e.external) : undefined;
      return { kind: "endpoints", endpoints: [identity, ...owned], addressesKnown: inventoryKnown };
    }
    case "tag": {
      const tagged = all.filter((e) => e.tags.includes(selector.tag));
      return { kind: "endpoints", endpoints: [makeEndpoint({ tags: [selector.tag] }), ...tagged], addressesKnown: inventoryKnown };
    }
    case "service": {
      const known = all.find((e) => e.service === selector.name);
      return { kind: "endpoints", endpoints: [known ?? makeEndpoint({ service: selector.name })], addressesKnown: !!known };
    }
    case "address":
    case "internet": {
      const set = selectorSet(selector)!;
      const inside = all.filter((e) => e.addresses.some((a) => setContains(set, a)));
      // One address of a known device stands for that device.
      if (inside.length === 1 && isSingleAddress(set)) return { kind: "endpoints", endpoints: inside, addressesKnown: true };
      return { kind: "addresses", set, endpoints: inside, inventoryKnown };
    }
    case "group":
    case "unknown-group":
    case "member":
    case "role":
    case "shared": {
      let members: string[] | null = null;
      if (selector.kind === "group") members = [...selector.members];
      else if (selector.kind !== "unknown-group" && selector.kind !== "shared" && directory.users?.length) {
        members = directory.users
          .map((u) => u.loginName?.toLowerCase())
          .filter((login): login is string => !!login && model.matchUser(selector, login) === "yes");
      }
      const logins = new Set(members ?? []);
      return { kind: "users", selector, members, endpoints: all.filter((e) => e.user && logins.has(e.user)), addressesKnown: inventoryKnown };
    }
    case "any":
    case "danger-all":
    case "tagged":
    case "self":
    case "external":
      return { kind: "opaque", selector };
    case "unsupported": {
      const named = findNamed(directory, raw);
      if (named.length) return { kind: "endpoints", endpoints: named, addressesKnown: true };
      if (inGraph) return { kind: "opaque", selector };
      const couldBeDevice = !/[:/\s]/.test(raw);
      return couldBeDevice && !inventoryKnown ? { kind: "unresolved", reason: NO_INVENTORY } : null;
    }
    default: {
      const unhandled: never = selector;
      return unhandled;
    }
  }
}

/** Whether every user the subject stands for is covered by the selector. */
function coverUsers(model: PolicyModel, subject: Extract<Subject, { kind: "users" }>, selector: Selector): Verdict {
  const own = subject.selector;
  if (selector.kind === "member" && !selector.domain && (own.kind === "member" || own.kind === "role")) return "yes";
  if (selector.kind === "member" && own.kind === "member" && selector.domain === own.domain) return "yes";
  if (selector.kind === "role" && own.kind === "role") {
    return verdict(selector.role === own.role || (selector.role === "admin" && own.role === "owner"));
  }
  if (selector.kind === "shared" || own.kind === "shared") return verdict(selector.kind === own.kind);
  if (!isUserSelector(selector)) return "no";
  if (own.kind === "unknown-group") {
    // A synced group holds tailnet members.
    if (selector.kind === "member" && !selector.domain) return "yes";
    return unknown(own.reason);
  }
  if (!subject.members) {
    if (selector.kind === "user") {
      const inside = model.matchUser(own, selector.login);
      return inside === "no" ? "no" : unknown("the tailnet user list is unavailable");
    }
    return unknown(selector.kind === "unknown-group" ? selector.reason : "the tailnet user list is unavailable");
  }
  if (subject.members.length === 0) return verdict(selector.kind === "member" && !selector.domain);
  return allOf(...subject.members.map((login) => model.matchUser(selector, login)));
}

function cover(model: PolicyModel, subject: Subject, raw: string, side: Side, edge: GraphEdge): Coverage {
  const selector = model.selector(raw);
  if (subject.kind === "unresolved") return { verdict: unknown(subject.reason) };
  if (selector.kind === "unsupported") return { verdict: unknown(selector.reason) };
  if (selector.kind === "danger-all") return { verdict: "yes" };

  // autogroup:self reaches the subject's devices only from the subject's own user.
  const onEndpoint = (e: Endpoint): Verdict => {
    if (selector.kind !== "self") return model.match(raw, side, e, e);
    if (!e.user) return e.kind === "unknown" ? unknown("the owner and tags of a device are unknown") : "no";
    return model.match(edge.source, "src", e, e);
  };
  const onEndpoints = (endpoints: Endpoint[]): Coverage => {
    const results = endpoints.map(onEndpoint);
    return { verdict: anyOf(results), some: results.some((r) => r !== "yes") };
  };

  switch (subject.kind) {
    case "endpoints": {
      // Services only accept connections.
      const endpoints = side === "src" ? subject.endpoints.filter((e) => e.kind !== "service") : subject.endpoints;
      if (endpoints.length === 0) return { verdict: "no" };
      if (selectorSet(selector)) {
        if (!subject.addressesKnown) return { verdict: unknown(NO_INVENTORY) };
        return onEndpoints(endpoints.filter((e) => e.addresses.length > 0));
      }
      if (!subject.addressesKnown && subject.endpoints[0].kind === "service" && (selector.kind === "tag" || selector.kind === "tagged")) {
        return { verdict: unknown("the tags of this service are unknown") };
      }
      const covered = onEndpoints(endpoints);
      // The first endpoint of an identity query carries only the identity.
      const identityOnly = endpoints.length > 1 && endpoints[0].addresses.length === 0;
      return identityOnly && onEndpoint(endpoints[0]) === "yes" ? { verdict: "yes" } : covered;
    }
    case "addresses": {
      if (selector.kind === "any") return { verdict: "yes" };
      const set = selectorSet(selector);
      if (set) return { verdict: verdict(setsOverlap(set, subject.set)), some: !setCovers(set, subject.set) };
      if (selector.kind === "service" && side === "src") return { verdict: "no" };
      const inTailnet = intersectSets(subject.set, TAILNET_SET);
      if (inTailnet.length === 0 && subject.endpoints.length === 0) return { verdict: "no" };
      if (!subject.inventoryKnown) return { verdict: unknown(NO_INVENTORY) };
      if (subject.endpoints.length === 0) {
        return { verdict: unknown("no known device has this address") };
      }
      const endpoints = side === "src" ? subject.endpoints.filter((e) => e.kind !== "service") : subject.endpoints;
      const covered = onEndpoints(endpoints);
      return { verdict: covered.verdict, some: covered.some || !isSingleAddress(subject.set) };
    }
    case "users": {
      if (selector.kind === "any") return { verdict: "yes" };
      if (selector.kind === "self") return cover(model, subject, edge.source, "src", edge);
      if (selectorSet(selector)) {
        if (!subject.addressesKnown) return { verdict: unknown(NO_INVENTORY) };
        if (!subject.members) return { verdict: unknown("the members of this group are unknown") };
        return { ...onEndpoints(subject.endpoints), some: true };
      }
      if (selector.kind === "external") return { verdict: unknown("refers to another tailnet") };
      return { verdict: coverUsers(model, subject, selector) };
    }
    case "opaque": {
      const own = subject.selector;
      if (own.kind === "tagged") {
        if (selector.kind === "any" || selector.kind === "tagged") return { verdict: "yes" };
        if (selector.kind === "tag") return { verdict: "yes", some: true };
        if (isIdentitySelector(selector)) return { verdict: "no" };
      }
      if (own.kind === "any" || own.kind === "danger-all" || own.kind === "self") return { verdict: "no" };
      if (selector.kind === "any") return { verdict: "yes" };
      return { verdict: unknown("cannot be compared with the queried selector") };
    }
    default: {
      const unhandled: never = subject;
      return unhandled;
    }
  }
}

function isSingleAddress(set: IpSet): boolean {
  return set.length === 1 && set[0].lo === set[0].hi;
}

function runQuery(
  graph: PolicyGraph,
  raw: string,
  direction: "inbound" | "outbound",
  filters?: QueryFilters,
  directory: Directory = {}
): QueryResult {
  const model = new PolicyModel(graph, directory);
  // Graph nodes for ipset entries keep their "add" or "remove" prefix.
  const asked = raw.replace(/^(add|remove)\s+/, "");
  const inGraph = graph.nodes.some((n) => n.id === raw) || (graph.nodeIdsBySelector[raw]?.length ?? 0) > 0;
  const subject = buildSubject(model, asked, inGraph);
  if (!subject) {
    return {
      focusNodeId: raw,
      direction,
      matches: [],
      touchedNodeIds: [],
      touchedEdgeIds: [],
      warnings: [{ code: "UNKNOWN_REFERENCE", message: `Selector not found: ${raw}` }],
      unevaluated: []
    };
  }

  const side: Side = direction === "outbound" ? "src" : "dst";
  if (subject.kind === "unresolved") {
    return {
      focusNodeId: raw,
      direction,
      matches: [],
      touchedNodeIds: [],
      touchedEdgeIds: [],
      warnings: graph.warnings,
      unevaluated: [{ selector: raw, reason: subject.reason }]
    };
  }
  const matches: AccessMatch[] = [];
  const unevaluated = new Map<string, UnevaluatedSelector>();
  const cache = new Map<string, Coverage>();

  for (const edge of filterAccessEdges(graph.edges, filters)) {
    const selector = side === "src" ? edge.source : edge.target;
    let coverage: Coverage;
    if (selector === asked) {
      coverage = { verdict: "yes" };
    } else {
      const key = selector === "autogroup:self" ? `${selector} ${edge.source}` : selector;
      coverage = cache.get(key) ?? cover(model, subject, selector, side, edge);
      cache.set(key, coverage);
    }
    if (coverage.verdict === "yes") {
      matches.push({
        sourceNodeId: edge.source,
        targetNodeId: edge.target,
        edgeId: edge.id,
        edgeType: edge.type as AccessEdgeKind,
        ruleRef: (edge.meta as AccessEdgeMeta).ruleRef,
        ...(coverage.some ? { partialCoverage: true } : {})
      });
    } else if (coverage.verdict !== "no") {
      unevaluated.set(`${selector}\n${coverage.verdict.unknown}`, { selector, reason: coverage.verdict.unknown });
    }
  }

  return {
    focusNodeId: raw,
    direction,
    matches,
    touchedNodeIds: Array.from(new Set(matches.flatMap((m) => [m.sourceNodeId, m.targetNodeId]))),
    touchedEdgeIds: matches.map((m) => m.edgeId),
    warnings: graph.warnings,
    unevaluated: [...unevaluated.values()],
    ...(model.definitions.defaultAllowAll ? { defaultAllowAll: true } : {})
  };
}

export function whatHasAccessTo(graph: PolicyGraph, selectorOrNodeId: string, filters?: QueryFilters, directory?: Directory): QueryResult {
  return runQuery(graph, selectorOrNodeId, "inbound", filters, directory);
}

export function whatCanAccess(graph: PolicyGraph, selectorOrNodeId: string, filters?: QueryFilters, directory?: Directory): QueryResult {
  return runQuery(graph, selectorOrNodeId, "outbound", filters, directory);
}
