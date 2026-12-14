import { useEffect, useRef } from 'react';
import * as monaco from 'monaco-editor';
import { configureMonacoYaml } from 'monaco-yaml';
import EditorWorker from 'monaco-editor/esm/vs/editor/editor.worker?worker';
import YamlWorker from 'monaco-yaml/yaml.worker?worker';

let yamlConfigured = false;

function ensureMonacoSetup() {
  if (yamlConfigured) return;
  yamlConfigured = true;
  (self as unknown as { MonacoEnvironment: unknown }).MonacoEnvironment = {
    getWorker(_moduleId: string, label: string) {
      if (label === 'yaml') {
        return new YamlWorker();
      }
      return new EditorWorker();
    },
  };
  configureMonacoYaml(monaco, {
    enableSchemaRequest: false,
    validate: true,
    hover: true,
    completion: true,
    schemas: [
      {
        uri: 'https://compose-spec.io/schema/compose-spec.json',
        fileMatch: ['*compose*.yaml', '*compose*.yml'],
        schema: {
          type: 'object',
          properties: {
            services: { type: 'object', additionalProperties: { type: 'object' } },
            networks: { type: 'object' },
            volumes: { type: 'object' },
            secrets: { type: 'object' },
            configs: { type: 'object' },
          },
        },
      },
    ],
  });
}

interface MonacoComposeIDEProps {
  stackId: string;
  filename: string;
  language: 'yaml' | 'ini';
  value: string;
  readOnly?: boolean;
  height?: string;
  onChange?: (next: string) => void;
}

export function MonacoComposeIDE({
  stackId,
  filename,
  language,
  value,
  readOnly = false,
  height = '420px',
  onChange,
}: MonacoComposeIDEProps) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const editorRef = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;

  useEffect(() => {
    ensureMonacoSetup();
    if (!containerRef.current) return;

    const uri = monaco.Uri.parse(`file:///stacks/${stackId}/${filename}`);
    let model = monaco.editor.getModel(uri);
    if (!model) {
      model = monaco.editor.createModel(value, language, uri);
    } else if (model.getValue() !== value) {
      model.setValue(value);
    }

    const editor = monaco.editor.create(containerRef.current, {
      model,
      theme: 'vs-dark',
      automaticLayout: true,
      minimap: { enabled: false },
      fontSize: 13,
      tabSize: 2,
      readOnly,
      scrollBeyondLastLine: false,
      wordWrap: 'on',
    });
    editorRef.current = editor;

    const sub = editor.onDidChangeModelContent(() => {
      onChangeRef.current?.(editor.getValue());
    });

    return () => {
      sub.dispose();
      editor.dispose();
      editorRef.current = null;
    };
  }, [stackId, filename, language, readOnly]);

  useEffect(() => {
    const ed = editorRef.current;
    if (!ed) return;
    const model = ed.getModel();
    if (model && model.getValue() !== value) {
      model.setValue(value);
    }
  }, [value]);

  return (
    <div
      ref={containerRef}
      style={{ height }}
      className="w-full overflow-hidden rounded-lg border border-slate-800 bg-slate-950"
    />
  );
}
