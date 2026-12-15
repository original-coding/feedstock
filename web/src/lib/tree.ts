// 管理页文件树：把文件路径（POSIX 相对路径）组织成可折叠目录树。
import type { FileDetail } from '../types';

export interface DirNode {
  name: string;
  path: string;
  dirs: DirNode[];
  files: FileDetail[];
}

function byName(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

export function buildFileTree(files: FileDetail[]): DirNode {
  const root: DirNode = { name: '', path: '', dirs: [], files: [] };
  for (const file of files) {
    const parts = file.path.split('/').filter((p) => p.length > 0);
    let node = root;
    for (let i = 0; i < parts.length - 1; i += 1) {
      const name = parts[i];
      const path = node.path ? `${node.path}/${name}` : name;
      let dir = node.dirs.find((d) => d.name === name);
      if (!dir) {
        dir = { name, path, dirs: [], files: [] };
        node.dirs.push(dir);
      }
      node = dir;
    }
    node.files.push(file);
  }
  const sortNode = (node: DirNode) => {
    node.dirs.sort((a, b) => byName(a.name, b.name));
    node.files.sort((a, b) => byName(a.path, b.path));
    node.dirs.forEach(sortNode);
  };
  sortNode(root);
  return root;
}
