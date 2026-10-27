import { useCallback, useEffect, useRef, useState } from 'react';
import type { CaseMeta } from '../api/types';

const MAX_COMPARED_HOSTS = 4;
const HOST_COMPARISON_STORAGE_PREFIX = 'thor-lens:timeline-host-comparison:v1';

function hostComparisonStorageKey(caseName: string, importTime: string): string {
  return [
    HOST_COMPARISON_STORAGE_PREFIX,
    encodeURIComponent(caseName),
    encodeURIComponent(importTime),
  ].join(':');
}

function validateComparedHostnames(
  hostnames: string[],
  availableHostnames: string[],
): string[] {
  if (availableHostnames.length <= 1) return [];
  const available = new Set(availableHostnames);
  return [...new Set(hostnames)]
    .filter((hostname) => available.has(hostname))
    .slice(0, MAX_COMPARED_HOSTS);
}

function comparedHostnamesEqual(left: string[], right: string[]): boolean {
  return left.length === right.length
    && left.every((hostname, index) => hostname === right[index]);
}

// The hosts the Timeline compares. A case with two to four hosts compares
// them all until the analyst chooses; that choice is stored per case import.
export function useHostComparison(meta: CaseMeta | null, availableHostnames: string[]) {
  const [comparedHostnames, setComparedHostnamesState] = useState<string[]>([]);
  const hostComparisonCaseRef = useRef<{
    key: string | null;
    hydrated: boolean;
    autoFollow: boolean;
  }>({
    key: null,
    hydrated: false,
    autoFollow: true,
  });
  const comparisonStorageKey = meta?.case_name
    ? hostComparisonStorageKey(meta.case_name, meta.import_time || '')
    : null;

  useEffect(() => {
    const currentCase = hostComparisonCaseRef.current;
    if (currentCase.key !== comparisonStorageKey) {
      hostComparisonCaseRef.current = {
        key: comparisonStorageKey,
        hydrated: false,
        autoFollow: true,
      };
      setComparedHostnamesState([]);
    }

    if (!comparisonStorageKey || availableHostnames.length === 0) return;

    if (!hostComparisonCaseRef.current.hydrated) {
      let storedSelection: string[] | null = null;
      try {
        const storedValue = window.localStorage.getItem(comparisonStorageKey);
        if (storedValue !== null) {
          const parsedValue: unknown = JSON.parse(storedValue);
          if (Array.isArray(parsedValue) && parsedValue.every((value) => typeof value === 'string')) {
            storedSelection = parsedValue;
          }
        }
      } catch (storageError) {
        console.warn('Could not restore the timeline host comparison:', storageError);
      }

      const initialSelection = validateComparedHostnames(
        storedSelection ?? (
          availableHostnames.length > 1 && availableHostnames.length <= MAX_COMPARED_HOSTS
            ? availableHostnames
            : []
        ),
        availableHostnames,
      );
      hostComparisonCaseRef.current = {
        key: comparisonStorageKey,
        hydrated: true,
        autoFollow: storedSelection === null,
      };
      setComparedHostnamesState(initialSelection);
      return;
    }

    // A live receiver case commonly starts with one host and discovers more
    // while it is already open. Keep the default comparison in sync up to the
    // four-host visual limit, but stop doing so as soon as the analyst makes an
    // explicit selection (which is persisted below).
    if (hostComparisonCaseRef.current.autoFollow) {
      const automaticSelection = availableHostnames.length > 1
        && availableHostnames.length <= MAX_COMPARED_HOSTS
        ? availableHostnames
        : [];
      if (!comparedHostnamesEqual(automaticSelection, comparedHostnames)) {
        setComparedHostnamesState(automaticSelection);
      }
      return;
    }

    const validatedSelection = validateComparedHostnames(comparedHostnames, availableHostnames);
    if (comparedHostnamesEqual(validatedSelection, comparedHostnames)) return;
    setComparedHostnamesState(validatedSelection);
    try {
      window.localStorage.setItem(comparisonStorageKey, JSON.stringify(validatedSelection));
    } catch (storageError) {
      console.warn('Could not save the timeline host comparison:', storageError);
    }
  }, [availableHostnames, comparedHostnames, comparisonStorageKey]);

  const setComparedHostnames = useCallback((hostnames: string[]) => {
    const validatedSelection = validateComparedHostnames(hostnames, availableHostnames);
    hostComparisonCaseRef.current.autoFollow = false;
    setComparedHostnamesState(validatedSelection);
    if (!comparisonStorageKey) return;
    try {
      window.localStorage.setItem(comparisonStorageKey, JSON.stringify(validatedSelection));
    } catch (storageError) {
      console.warn('Could not save the timeline host comparison:', storageError);
    }
  }, [availableHostnames, comparisonStorageKey]);

  return { comparedHostnames, setComparedHostnames };
}
