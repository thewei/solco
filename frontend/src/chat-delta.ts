/**
 * [INPUT]: Go ChatDelta suffix-patch event and the last accepted ChatBridgeState
 * [OUTPUT]: applyChatDelta — strictly ordered, same-conversation immutable patch or null for snapshot repair
 * [POS]: The one cross-platform Chat page reducer for streamed turns; desktop+mobile share this source
 * [PROTOCOL]: 变更时更新此头部，然后检查 CLAUDE.md
 */
import type { ChatBridgeState, ChatDelta } from "./mygo";

/** Bounded suffix window shared across Go chat_delta.go, frontend chat-delta.ts, and mobile host-delta.ts. */
export const CHAT_DELTA_TAIL_LIMIT = 3;

/** Only a matching full baseline may be patched. Never invent missed rows or shift older turns. */
export function applyChatDelta(
  previous: ChatBridgeState | null,
  delta: ChatDelta,
): ChatBridgeState | null {
  if (
    !previous ||
    previous.seq !== delta.baseSeq ||
    previous.conversationId !== delta.conversationId ||
    delta.seq <= delta.baseSeq ||
    !Number.isSafeInteger(delta.start) ||
    delta.start < Math.max(0, previous.turns.length - CHAT_DELTA_TAIL_LIMIT) ||
    delta.start > previous.turns.length ||
    delta.turns.length > CHAT_DELTA_TAIL_LIMIT
  ) return null;

  return {
    ...previous,
    seq: delta.seq,
    turns: [...previous.turns.slice(0, delta.start), ...delta.turns],
  };
}
