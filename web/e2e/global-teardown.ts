/**
 * Завершение сквозной проверки: остановка transitlab-api и удаление
 * временного каталога с ключами, планом и журналом.
 */
import { rmSync } from 'node:fs';

export default function globalTeardown(): void {
  const pid = Number(process.env.E2E_API_PID);
  if (Number.isInteger(pid) && pid > 0) {
    try {
      process.kill(pid, 'SIGTERM');
    } catch (err) {
      console.warn('transitlab-api already stopped', err);
    }
  }
  const work = process.env.E2E_WORK_DIR;
  if (work && work.includes('transitlab-web-e2e-')) {
    rmSync(work, { recursive: true, force: true });
  }
}
