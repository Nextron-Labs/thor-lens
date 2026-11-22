import { useCallback, useEffect, useMemo, useState } from 'react';
import * as api from '../api/client';
import type { MutedReason, MutedReasonsResponse } from '../api/types';
import { reasonKey, type ReasonIdentity } from '../utils/mutedReasons';

const NONE: MutedReasonsResponse = { reasons: [], paused: false };

// The muted rules of the open case. A change of them changes the scores of
// the whole case, so `revision` counts the changes made here: the views that
// show scores read them again when it rises. The list as the case had it when
// it was opened is no change: the server applied it before the first query.
export function useMutedReasons() {
  const [listed, setListed] = useState<MutedReasonsResponse>(NONE);
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    api.getMutedReasons(controller.signal)
      .then((answer) => setListed({ reasons: answer.reasons ?? [], paused: answer.paused }))
      .catch((error: unknown) => {
        // Without the list the case shows the scores the server computes,
        // and the Reasons tab marks no rule as muted.
        if (!controller.signal.aborted) console.warn('Could not load the muted rules:', error);
      });
    return () => controller.abort();
  }, []);

  const apply = useCallback((answer: MutedReasonsResponse) => {
    setListed({ reasons: answer.reasons ?? [], paused: answer.paused });
    setRevision((count) => count + 1);
  }, []);
  const byKey = useMemo(
    () => new Map(listed.reasons.map((reason) => [reasonKey(reason), reason])),
    [listed.reasons],
  );
  const find = useCallback((identity: ReasonIdentity) => byKey.get(reasonKey(identity)), [byKey]);
  // Returns the entry that mutes the rule now.
  const mute = useCallback(async (identity: ReasonIdentity): Promise<MutedReason | undefined> => {
    const answer = await api.addMutedReason(identity.kind, identity.name);
    apply(answer);
    return answer.reasons?.find((reason) => reasonKey(reason) === reasonKey(identity));
  }, [apply]);
  const unmute = useCallback(async (reason: MutedReason) => {
    apply(await api.removeMutedReason(reason.id));
  }, [apply]);
  const setPaused = useCallback(async (paused: boolean) => {
    apply(await api.setMutedReasonsPaused(paused));
  }, [apply]);

  return { ...listed, find, mute, unmute, setPaused, revision };
}
