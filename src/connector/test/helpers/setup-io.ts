// Scripted SetupIo for setup tests: captures output, records prompts and returns scripted
// answers (matched by a substring of the prompt question).

import type { CommandResult, SetupIo } from '../../src/setup';

export interface TestIoOptions {
  env?: NodeJS.ProcessEnv;
  interactive?: boolean;
  /** Answers keyed by a substring of the prompt question. */
  answers?: Record<string, string | ((question: string) => string)>;
  stdin?: string;
  platform?: NodeJS.Platform;
  elevated?: boolean;
  runCommand?: (command: string, args: string[], options?: { interactive?: boolean }) => CommandResult;
}

export interface TestIo {
  io: SetupIo;
  stdout: () => string;
  stderr: () => string;
  prompts: string[];
}

export function makeTestIo(options: TestIoOptions = {}): TestIo {
  let stdoutText = '';
  let stderrText = '';
  const prompts: string[] = [];
  const answers = options.answers ?? {};
  const answerFor = (question: string): string => {
    for (const [key, value] of Object.entries(answers)) {
      if (question.includes(key)) {
        return typeof value === 'function' ? value(question) : value;
      }
    }
    throw new Error(`no scripted answer for prompt: ${question}`);
  };
  const io: SetupIo = {
    stdout: (text) => {
      stdoutText += text;
    },
    stderr: (text) => {
      stderrText += text;
    },
    env: options.env ?? {},
    stdinIsTty: options.interactive ?? false,
    prompt: async (question) => {
      prompts.push(question);
      return answerFor(question);
    },
    promptSecret: async (question) => {
      prompts.push(question);
      return answerFor(question);
    },
    readStdin: () => Buffer.from(options.stdin ?? '', 'utf8'),
    platform: options.platform ?? process.platform,
    isElevated: () => options.elevated ?? false,
    runCommand: options.runCommand ?? (() => ({ status: 0 })),
  };
  return {
    io,
    stdout: () => stdoutText,
    stderr: () => stderrText,
    prompts,
  };
}
