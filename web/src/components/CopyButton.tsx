import { useState } from 'react';
import { Button } from './Button.tsx';

interface CopyButtonProps {
  value: string;
  label: string;
}

const results = { copied: 'Copied', failed: 'Copy failed. Select the text instead.' };

export function CopyButton({ value, label }: CopyButtonProps) {
  const [result, setResult] = useState<{ kind: keyof typeof results; turn: number } | null>(null);

  function show(kind: keyof typeof results) {
    setResult((previous) => ({ kind, turn: (previous?.turn ?? 0) + 1 }));
  }

  async function copy() {
    try {
      await navigator.clipboard.writeText(value);
      show('copied');
    } catch {
      show('failed');
    }
  }

  return (
    <span className="copy">
      <Button onClick={() => void copy()}>{label}</Button>
      {/* Its own live region, because a modal dialog hides the shared one. */}
      <span className="copy-result" role="status">
        {result ? <span key={result.turn}>{results[result.kind]}</span> : null}
      </span>
    </span>
  );
}
