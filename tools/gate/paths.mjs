// Paths are derived from this file's location, so the scripts work from wherever call-app is checked out.
import path from "node:path";
import { fileURLToPath } from "node:url";

export const appRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "../..");
export const defaultTokenBin = path.join(appRoot, "bin", process.platform === "win32" ? "roomtoken.exe" : "roomtoken");
export const callLogDir = path.join(appRoot, "calllogs");
export const labOutDir = path.join(appRoot, "tools", "gate", "out-lab");
