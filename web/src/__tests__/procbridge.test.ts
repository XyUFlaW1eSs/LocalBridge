import { describe, expect, it } from 'vitest';
import { normalizeRouteHash, resolveToolForHash, TOOL_REGISTRY } from '../registry';

describe('ProcBridge route & registry integration', () => {
  it('registers procbridge route and resolves lazy tool module', () => {
    expect(normalizeRouteHash('#procbridge')).toBe('procbridge');
    const tool = resolveToolForHash('procbridge');
    expect(tool.id).toBe('procbridge');
    expect(tool.defaultHash).toBe('procbridge');
    expect(tool.icon).toBe('procbridge');
    expect(TOOL_REGISTRY.some((m) => m.id === 'procbridge')).toBe(true);
  });

  it('computes procbridge badge from active connections', () => {
    const tool = resolveToolForHash('procbridge');
    const count = tool.badgeCount?.({
      pendingApprovals: 0,
      activeTransfers: 0,
      hasUnsavedSettings: false,
      airdropEnabled: false,
      airdropPendingReceives: 0,
      procbridgeEnabled: true,
      procbridgeActiveConns: 4,
    });
    expect(count).toBe(4);
  });
});
