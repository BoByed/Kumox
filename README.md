# Kumox — Kubernetes + Proxmox LXC Custom Autoscaler

ระบบควบคุมการขยายและลดขนาดโหนด (Custom Autoscaler Controller) สำหรับคลัสเตอร์ Kubernetes (`kubeadm`) ที่ทำงานบน Proxmox LXC ร่วมกับสถาปัตยกรรมเครือข่าย OPNsense DHCP และกลยุทธ์ Pull-based Bootstrap

## โครงสร้างโปรเจกต์ (Project Structure)

```text
Kumox/
├── cmd/kumox/                # Entrypoint หลัก (Controller Loop + HTTP/SSE Server)
├── configs/                  # ไฟล์ตั้งค่าระบบตัวอย่าง (kumox.example.yaml)
├── internal/
│   ├── api/                  # REST API, SSE Stream และ Pull-based Bootstrap Endpoint
│   ├── bootstrap/            # Registry สำหรับจัดการคำขอ Join Node แบบชั่วคราวและครั้งเดียว
│   ├── config/               # โครงสร้าง Config และการตรวจสอบความถูกต้อง
│   ├── k8s/                  # Client Interface & Mock สำหรับ Kubernetes API
│   ├── metrics/              # Client Interface & Mock สำหรับ Prometheus (PromQL)
│   ├── model/                # Domain Models และ DTOs ร่วมกันทั้งระบบ
│   ├── proxmox/              # Client Interface & Mock สำหรับ Proxmox VE API
│   └── scaler/               # Core Control Loop, Strategy (Balanced/Consolidation), Stability & EventHub
├── scripts/lxc-template/     # สคริปต์และ systemd unit สำหรับฝังใน LXC Template
└── web/                      # หน้าเว็บแดชบอร์ด (Svelte 5 + Vite + TypeScript + Tailwind CSS)
```

## การรันในโหมดพัฒนา (Mock Mode)

โหมด `mock` จำลองเครื่อง Proxmox, Kubernetes Worker Nodes และค่า Metrics จาก Prometheus ในหน่วยความจำ เพื่อให้พัฒนาและทดสอบ Flow การทำงานร่วมกับ Dashboard ได้ทันที

### 1. รัน Backend (Go)
```powershell
cd e:\Wok\Y4T1\Project\Kumox
go run ./cmd/kumox
```
เซิร์ฟเวอร์จะเปิดให้บริการที่ `http://localhost:8080`

### 2. รัน Frontend (Svelte 5 + Vite)
```powershell
cd e:\Wok\Y4T1\Project\Kumox\web
npm install
npm run dev
```
เปิดเว็บแดชบอร์ดได้ที่ `http://localhost:5173` (proxy `/api` ไปยัง `:8080` อัตโนมัติ)

## แผนการพัฒนาในขั้นถัดไป (Implementation Roadmap)

1. **`proxmox` (Live Client)**: เชื่อมต่อ Proxmox VE REST API จริง (Clone LXC Template, Start, Stop, Destroy, Host Stats)
2. **`k8s` (Live Client)**: เชื่อมต่อ `k8s.io/client-go` (List Nodes/Pods, Cordon, Drain โดยเคารพ PDB, Delete Node, สร้าง Bootstrap Token)
3. **`metrics` (Live Client)**: เชื่อมต่อ Prometheus HTTP API ยิง PromQL ดึงค่า CPU/Memory
4. **`bootstrap` (LXC Template Integration)**: ทดสอบ Pull-based Bootstrap (`POST /api/internal/bootstrap`) กับ `kubeadm join` บน Proxmox จริง
5. **`scaler` (Tuning & Auto-Healing)**: ปรับแต่ง Hysteresis, Cooldown, Stabilization Window และการจัดการข้อผิดพลาด
6. **`web` (Dashboard Polish)**: เพิ่มกราฟประวัติ Metrics, การตั้งค่า Thresholds และ Chaos/Load Testing Views
