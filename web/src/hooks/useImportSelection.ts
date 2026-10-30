import { useCallback, useRef, useState } from 'react';
import type { ImportFormErrors } from '../utils/importFlow';
import { deriveCaseName } from '../utils/setupImport';

interface ImportSelectionOptions {
  // A service case is active: no file is added or removed.
  blocked: boolean;
  // Clears the form error that a change of the selection answers.
  clearFormError: (error: keyof ImportFormErrors) => void;
}

/**
 * What the analyst chose on the import form: the files, the case name, the
 * log timezone and whether the advanced settings are open. The page shows
 * the progress instead of the form while an upload runs, so the selection
 * lives here and a cancelled or refused upload returns to it unchanged.
 * The first file names the case until the analyst edits the name.
 */
export function useImportSelection({ blocked, clearFormError }: ImportSelectionOptions) {
  // The form's file input, emptied with the selection.
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [files, setFiles] = useState<File[]>([]);
  const [caseName, setCaseName] = useState('');
  const [caseNameEdited, setCaseNameEdited] = useState(false);
  const [logTimezone, setLogTimezone] = useState('Local');
  const [advancedOpen, setAdvancedOpen] = useState(false);

  const addFiles = useCallback((nextFiles: FileList | File[]) => {
    if (blocked) return;
    const addedFiles = Array.from(nextFiles);
    if (addedFiles.length === 0) return;
    if (files.length === 0 && !caseNameEdited) {
      setCaseName(deriveCaseName(addedFiles[0].name));
      clearFormError('caseNameError');
    }
    setFiles((selectedFiles) => [...selectedFiles, ...addedFiles]);
    clearFormError('submitError');
  }, [blocked, caseNameEdited, clearFormError, files.length]);

  const removeFile = (indexToRemove: number) => {
    if (blocked) return;
    setFiles((selectedFiles) => (
      selectedFiles.filter((_, index) => index !== indexToRemove)
    ));
    clearFormError('submitError');
  };

  const clearFiles = () => {
    if (blocked) return;
    setFiles([]);
    if (fileInputRef.current) fileInputRef.current.value = '';
    clearFormError('submitError');
  };

  const editCaseName = (value: string) => {
    setCaseName(value);
    setCaseNameEdited(true);
    clearFormError('caseNameError');
  };

  const editLogTimezone = (value: string) => {
    setLogTimezone(value);
    clearFormError('logTimezoneError');
  };

  return {
    fileInputRef,
    files,
    caseName,
    logTimezone,
    advancedOpen,
    setAdvancedOpen,
    addFiles,
    removeFile,
    clearFiles,
    editCaseName,
    editLogTimezone,
  };
}

export type ImportSelection = ReturnType<typeof useImportSelection>;
