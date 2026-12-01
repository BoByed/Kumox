# คู่มือตั้งค่า Proxmox LXC Template สำหรับ Kumox (Pull-based Bootstrap)

โฟลเดอร์นี้ประกอบด้วยไฟล์สำหรับฝังลงใน Ubuntu LXC Template เพื่อให้ Worker Node ที่ถูก Clone ขึ้นมาใหม่สามารถขอ Bootstrap Token จาก Kumox Controller และรัน `kubeadm join` เข้าคลัสเตอร์ได้อัตโนมัติ (โดยไม่ต้องเปิด SSH)

---

## 1. ค่าที่ต้องเปลี่ยนก่อนนำไปใช้งาน

มีเพียง **2 ค่า** ที่ต้องแก้ไขให้ตรงกับสภาพแวดล้อมจริง โดยให้แก้ใน **`kumox-bootstrap.service`** เป็นหลัก (systemd จะส่งค่าเข้าไปทับค่า default ใน `.sh`) และแนะนำให้แก้ค่า fallback ใน **`kumox-bootstrap.sh`** ให้ตรงกันด้วย

| ตัวแปร | ไฟล์ที่แก้ | ต้องเปลี่ยนเป็นอะไร | หมายเหตุ |
| :--- | :--- | :--- | :--- |
| **`KUMOX_URL`** | `kumox-bootstrap.service` (บรรทัด `Environment="KUMOX_URL=..."`)<br>`kumox-bootstrap.sh` (ค่า default หลัง `:-`) | `http://<IP_เครื่องที่รัน_Kumox>:8080/api/internal/bootstrap` | **อย่าลืมใส่พอร์ต `:8080`** (หรือตาม `server.listen_addr` ใน `configs/kumox.yaml`) และต้องเป็น IP ที่ LXC ใหม่เข้าถึงได้ |
| **`BOOTSTRAP_SECRET`** | `kumox-bootstrap.service` (บรรทัด `Environment="BOOTSTRAP_SECRET=..."`)<br>`kumox-bootstrap.sh` (ค่า default หลัง `:-`) | `<ค่า shared_secret ที่ตั้งไว้ใน configs/kumox.yaml>` | ต้องตรงกับ `bootstrap.shared_secret` ใน `configs/kumox.yaml` แบบตัวต่อตัว |

---

## 2. ค่าที่ไม่ต้องแก้ (ระบบจัดการให้อัตโนมัติ)

ตัวแปรอื่นๆ ใน `kumox-bootstrap.sh` จะถูกสร้างหรือส่งมาให้เองตอนเครื่องบูต:

| ตัวแปร | ที่มาของค่า |
| :--- | :--- |
| **`HOSTNAME`** | ดึงจาก `$(hostname)` ของตัว LXC เอง (Kumox สั่ง Proxmox ตั้งชื่อให้ตอน Clone เช่น `k8s-worker-200`) |
| **`RESP`** | JSON response จาก Kumox endpoint `POST /api/internal/bootstrap` |
| **`APISERVER`** | แกะจาก `.apiserver` ใน `RESP` (มาจาก `kubernetes.api_server_endpoint` ใน `configs/kumox.yaml`) |
| **`TOKEN`** | แกะจาก `.token` ใน `RESP` (Kumox สร้าง `kubeadm` Bootstrap Token อายุสั้นให้ใหม่ผ่าน Kubernetes API) |
| **`CA_HASH`** | แกะจาก `.ca_cert_hash` ใน `RESP` (Kumox คำนวณ SHA-256 ของ Cluster CA ให้โดยอัตโนมัติ) |

---

## 3. ขั้นตอนติดตั้งใน Ubuntu LXC ก่อนแปลงเป็น Template

### ขั้นที่ 1: ติดตั้ง `jq` และเปิด `kubelet`
```bash
apt-get update
apt-get install -y jq
systemctl enable kubelet
```
*(หากเพิ่ม apt repo ของ Kubernetes ด้วย `echo ... kubernetes.list` ให้ตรวจสอบว่าใช้ไฟล์ที่อ้าง `[signed-by=/etc/apt/keyrings/kubernetes-apt-keyring.gpg]` เพียงบรรทัดเดียว ไม่ถูกทับด้วย `[trusted=yes]`)*

### ขั้นที่ 2: ทำ `/dev/kmsg` ให้ถาวรทุกครั้งที่ Reboot
`kumox-bootstrap.service` รันเฉพาะครั้งแรกที่ยังไม่เคย join หาก Worker LXC มีการรีบูตภายหลัง `kubelet` ยังต้องใช้ `/dev/kmsg`:
```bash
mkdir -p /etc/systemd/system/kubelet.service.d
cat <<'EOF' > /etc/systemd/system/kubelet.service.d/20-lxc-kmsg.conf
[Service]
ExecStartPre=/bin/sh -c '[ -e /dev/kmsg ] || ln -s /dev/console /dev/kmsg'
EOF
```

### ขั้นที่ 3: วางไฟล์และเปิดใช้งาน `kumox-bootstrap.service`
1. คัดลอก `kumox-bootstrap.sh` ไปที่ `/usr/local/bin/kumox-bootstrap.sh` และให้สิทธิ์รัน:
   ```bash
   chmod +x /usr/local/bin/kumox-bootstrap.sh
   ```
2. คัดลอก `kumox-bootstrap.service` (ที่แก้ `KUMOX_URL` และ `BOOTSTRAP_SECRET` แล้ว) ไปที่ `/etc/systemd/system/kumox-bootstrap.service`
3. สั่ง **enable** เท่านั้น (**ห้าม** `systemctl start` ในเครื่อง Template):
   ```bash
   systemctl daemon-reload
   systemctl enable kumox-bootstrap.service
   ```

### ขั้นที่ 4: (แนะนำ) Pre-pull Images เพื่อเร่งความเร็วตอน Scale-Out
```bash
kubeadm config images pull --kubernetes-version=v1.31.0 || true
```
*(ปรับเลขเวอร์ชันให้ตรงกับ `kubeadm version` ที่ติดตั้ง)*

### ขั้นที่ 5: ล้างค่าเฉพาะเครื่องก่อนปิดเพื่อแปลงเป็น Template (สำคัญมาก)
> **ห้ามข้ามขั้นตอนนี้:** หากไม่ล้าง `/etc/machine-id` ทุก LXC ที่ถูก Clone ออกมาจะได้ DHCP client-id ซ้ำกัน ทำให้ **OPNsense แจก IP ซ้ำกันทุกเครื่อง**

```bash
rm -rf /etc/kubernetes/kubelet.conf /etc/kubernetes/pki /etc/cni/net.d
truncate -s 0 /etc/machine-id
rm -f /var/lib/dbus/machine-id
apt-get clean
rm -rf /var/lib/apt/lists/* /tmp/*
```

### ขั้นที่ 6: ปิด Container และแปลงเป็น Template บนโฮสต์ Proxmox
รันคำสั่งบนเครื่อง Proxmox Host ที่เก็บ Container ต้นแบบ (เช่น `VMID 10001`):
```bash
pct shutdown 10001
pct template 10001
```

จากนั้นทดสอบจากฝั่ง Kumox ด้วยโหมดตรวจสอบความพร้อม (Read-Only):
```bash
./kumox -config ./configs/kumox.yaml -check
```
หากเห็น `Proxmox Template/Source 10001 found ... (template=true, status=stopped)` แสดงว่า Template พร้อมใช้งานกับ Kumox แล้วครับ
