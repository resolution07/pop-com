/*
 * icsp_uno.ino — HV ICSP programmer for PIC18F458 (OP-COM USB V2)
 *
 * Target board: Arduino Uno / Nano (ATmega328P, 5V logic, 16 MHz).
 * PIC: PIC18F458-1/PT (TQFP-44), HV ICSP per Microchip DS39576C
 *      ("PIC18FXX2/XX8 Flash Microcontroller Programming Specification").
 *
 * Wiring (see programmer/README.md):
 *   Arduino D2  (PGC)  --[220..330 Ohm]--> PIC RB6 (TQFP-44 pin 16)
 *   Arduino D3  (PGD)  --[220..330 Ohm]--> PIC RB7 (TQFP-44 pin 17)
 *   Arduino D4  -> 1 kOhm -> base of NPN in VPP switch (HIGH = +12V to MCLR/VPP)
 *   Arduino D5  -> 1 kOhm -> base of NPN low-side (HIGH = pull MCLR/VPP to GND)
 *   Arduino GND <-> OP-COM GND
 *   OP-COM board is powered from its own USB (5V); do NOT feed 5V from Arduino VDD.
 *   VPP switch: PNP emitter to +12V, base via 10k to +12V and to collector of NPN,
 *   NPN emitter to GND, base via 1k to D4 (10k base-emitter pulldown). PNP collector
 *   via 1k to PIC MCLR/VPP (pin 18). MCLR low-side NPN: collector via 220 Ohm to
 *   MCLR/VPP, emitter GND, base via 1k to D5 (10k pulldown).
 *
 * Never enable VPP and MCLR low-side at the same time (interlocked in code below).
 *
 * Serial protocol (115200 8N1, line-based ASCII):
 *   Request:  <payload>*<XX>\n   XX = XOR of all ASCII chars of payload (2 hex digits)
 *   Response: <payload>*<XX>\n
 *
 *   PING                    -> PONG
 *   ENTER                   -> OK            enter HV ICSP (VPP on)
 *   EXIT                    -> OK            leave programming mode, release lines
 *   R <addr6> <len2hex>     -> OK <datahex>  read 1..64 bytes (flash/config/ID/EEPROM)
 *   W <addr6> <len2hex> <datahex> -> OK      write code flash, len multiple of 8 (<=64)
 *   C <addr6> <datahex>     -> OK            write configuration bytes (0x300000..0x30000D)
 *   I <data16hex>           -> OK            write 8 ID bytes at 0x200000..0x200007
 *   P <addr2hex> <datahex>  -> OK            write data EEPROM bytes (0x00..0xFF)
 *   E                       -> OK            bulk erase chip (erase option 0x80)
 *   ERR <reason>
 */

#include <Arduino.h>

// Uno pins D2..D5 are PORTD bits 2..5.
#define PGC_BIT      2
#define PGD_BIT      3
#define VPP_BIT      4
#define MCLR_LOW_BIT 5

static const unsigned long HALF_US = 2;  // ~125 kHz SCLK, much slower than 10 MHz max

// 4-bit ICSP commands (DS39576C Table 2-3)
static const uint8_t CMD_CORE            = 0x0; // 0000: 16-bit core instruction
static const uint8_t CMD_TABLAT_SHIFT    = 0x2; // 0010: shift out TABLAT
static const uint8_t CMD_TBLREAD         = 0x8; // 1000: Table Read
static const uint8_t CMD_TBLREAD_POSTINC = 0x9; // 1001: Table Read, post-increment
static const uint8_t CMD_TBLWRITE        = 0xC; // 1100: Table Write
static const uint8_t CMD_TBLWRITE_POST2  = 0xD; // 1101: Table Write, post-increment by 2
static const uint8_t CMD_TBLWRITE_START  = 0xF; // 1111: Table Write, start programming

// Core instruction opcodes used below
static const uint16_t INSTR_BSF_EEPGD   = 0x8EA6; // BSF EECON1, EEPGD
static const uint16_t INSTR_BSF_CFGS    = 0x8CA6; // BSF EECON1, CFGS
static const uint16_t INSTR_BCF_CFGS    = 0x9CA6; // BCF EECON1, CFGS
static const uint16_t INSTR_BCF_EEPGD   = 0x9EA6; // BCF EECON1, EEPGD
static const uint16_t INSTR_BSF_WREN    = 0x84A6; // BSF EECON1, WREN (bit 2!)
static const uint16_t INSTR_BCF_WREN    = 0x94A6; // BCF EECON1, WREN
static const uint16_t INSTR_BSF_FREE    = 0x88A6; // BSF EECON1, FREE
static const uint16_t INSTR_BSF_WR      = 0x82A6; // BSF EECON1, WR
static const uint16_t INSTR_BSF_RD      = 0x80A6; // BSF EECON1, RD

static const uint16_t INSTR_MOVWF_TBLPTRU = 0x6EF8;
static const uint16_t INSTR_MOVWF_TBLPTRH = 0x6EF7;
static const uint16_t INSTR_MOVWF_TBLPTRL = 0x6EF6;
static const uint16_t INSTR_MOVWF_TABLAT  = 0x6EF5;
static const uint16_t INSTR_MOVWF_EEADR   = 0x6EA9;
static const uint16_t INSTR_MOVWF_EEADRH  = 0x6EAA;
static const uint16_t INSTR_MOVWF_EEDATA  = 0x6EA8;
static const uint16_t INSTR_MOVWF_EECON2  = 0x6EA7;

static bool progMode = false;

static char lineBuf[256];
static size_t lineLen = 0;
static char outBuf[400];
static uint8_t dataBuf[64];

// ---------------------------------------------------------------------------
// Low-level bit-banging (direct PORTD access)
// ---------------------------------------------------------------------------

static inline void pgcLow()  { PORTD &= ~(1 << PGC_BIT); }
static inline void pgcHigh() { PORTD |=  (1 << PGC_BIT); }
static inline void pgdLow()  { PORTD &= ~(1 << PGD_BIT); }
static inline void pgdHigh() { PORTD |=  (1 << PGD_BIT); }

static inline void pgdOutput() {
  DDRD |= (1 << PGD_BIT);
}

static inline void pgdInput() {
  DDRD &= ~(1 << PGD_BIT);
  PORTD &= ~(1 << PGD_BIT); // pull-up off
}

// Shift one bit out on PGD, clock PGC. Data is set before the rising edge
// and held through the falling edge (LSb first everywhere).
static inline void clockBit(uint8_t bit) {
  if (bit) pgdHigh(); else pgdLow();
  delayMicroseconds(HALF_US);
  pgcHigh();
  delayMicroseconds(HALF_US);
  pgcLow();
  delayMicroseconds(HALF_US);
}

static void send4(uint8_t cmd) {
  pgdOutput();
  for (uint8_t i = 0; i < 4; i++) clockBit((cmd >> i) & 1);
}

static void send16(uint16_t data) {
  pgdOutput();
  for (uint8_t i = 0; i < 16; i++) clockBit((data >> i) & 1);
}

static void send8Zeros() {
  pgdOutput();
  for (uint8_t i = 0; i < 8; i++) clockBit(0);
}

// Read 8 bits shifted out by PIC, LSb first. Caller must already have
// supplied the 8 dummy operand clocks before calling this.
static uint8_t readByte() {
  pgdInput();
  delayMicroseconds(1);
  uint8_t v = 0;
  for (uint8_t i = 0; i < 8; i++) {
    pgcHigh();
    delayMicroseconds(HALF_US);
    if (PIND & (1 << PGD_BIT)) v |= (1 << i);
    pgcLow();
    delayMicroseconds(HALF_US);
  }
  pgdOutput();
  pgdLow();
  return v;
}

// Core instruction: 0000 + 16-bit instruction word.
static void core(uint16_t instr) {
  send4(CMD_CORE);
  send16(instr);
  delayMicroseconds(2);
}

// Set TBLPTR to a 24-bit byte address.
static void setTBLPTR(uint32_t addr) {
  core(0x0E00 | ((addr >> 16) & 0xFF));
  core(INSTR_MOVWF_TBLPTRU);
  core(0x0E00 | ((addr >> 8) & 0xFF));
  core(INSTR_MOVWF_TBLPTRH);
  core(0x0E00 | (addr & 0xFF));
  core(INSTR_MOVWF_TBLPTRL);
}

// Table Read / Shift out TABLAT: 4-bit cmd + 8 dummy clocks + 8 data clocks.
static uint8_t readTableByte(uint8_t cmd) {
  send4(cmd);
  send8Zeros();
  return readByte();
}

// ---------------------------------------------------------------------------
// Programming primitives
// ---------------------------------------------------------------------------

// "Table Write, Start Programming" (1111) or config byte write is always
// followed by a NOP where the 4th SCLK is held high for P9 (>= 1 ms).
static void nopAndHoldP9() {
  pgdOutput();
  pgdLow();
  clockBit(0);
  clockBit(0);
  clockBit(0);
  // 4th clock of NOP: hold SCLK high for P9
  delayMicroseconds(HALF_US);
  pgcHigh();
  delay(2);                 // P9 min 1 ms (use 2 ms margin)
  pgcLow();
  delayMicroseconds(20);    // P10 min 5 us
  send16(0x0000);           // 16-bit NOP operand
  delayMicroseconds(10);
}

static void enterProg() {
  if (progMode) return;
  PORTD &= ~(1 << VPP_BIT);
  // Hold MCLR low first (PIC in reset -> its pins are high-Z), then drive PGC/PGD low.
  PORTD |= (1 << MCLR_LOW_BIT);
  delay(5);
  PORTD &= ~((1 << PGC_BIT) | (1 << PGD_BIT));
  DDRD |= (1 << PGC_BIT) | (1 << PGD_BIT);
  delayMicroseconds(10);
  // Break-before-make: release low-side, then raise VPP to ~12V.
  PORTD &= ~(1 << MCLR_LOW_BIT);
  delayMicroseconds(100);
  PORTD |= (1 << VPP_BIT);
  delay(5);
  progMode = true;
}

static void exitProg() {
  // Remove VPP and release PGC/PGD to high-Z so the running PIC can drive RB6/RB7.
  PORTD &= ~((1 << VPP_BIT) | (1 << PGC_BIT) | (1 << PGD_BIT));
  DDRD &= ~((1 << PGC_BIT) | (1 << PGD_BIT));
  delay(2);
  // MCLR reset pulse: start firmware from reset.
  PORTD |= (1 << MCLR_LOW_BIT);
  delay(2);
  PORTD &= ~(1 << MCLR_LOW_BIT);
  delay(2);
  progMode = false;
}

// Bulk erase: write erase option to 3C0004h (Table 3-2), hold SDATA low,
// wait P11 (>= 10 ms; use 100 ms).
static void bulkErase(uint8_t option) {
  pgdOutput();
  pgdLow();
  setTBLPTR(0x3C0004);
  send4(CMD_TBLWRITE);
  send16((uint16_t)option);   // option is the low byte, e.g. 0x0080
  send4(CMD_CORE);            // NOP 0000
  send16(0x0000);
  delay(100);                 // P11 + margin, SDATA low
}

// Write one or more 8-byte rows of code flash in single-panel mode.
// len must be a multiple of 8 and addr must be 8-byte aligned.
static void writeFlashRows(uint32_t addr, const uint8_t *data, size_t len) {
  pgdOutput();
  pgdLow();

  // Enable single-panel writes: EECON1 = EEPGD|CFGS|WREN, TBLPTR=3C0006, write 00h.
  core(INSTR_BSF_EEPGD);
  core(INSTR_BSF_CFGS);
  core(INSTR_BSF_WREN);
  setTBLPTR(0x3C0006);
  send4(CMD_TBLWRITE);
  send16(0x0000);

  // Direct access to code memory: EEPGD=1, CFGS=0.
  core(INSTR_BSF_EEPGD);
  core(INSTR_BCF_CFGS);

  for (size_t off = 0; off < len; off += 8) {
    setTBLPTR(addr + off);
    const uint8_t *p = data + off;
    send4(CMD_TBLWRITE_POST2); send16((uint16_t)p[0] | ((uint16_t)p[1] << 8));
    send4(CMD_TBLWRITE_POST2); send16((uint16_t)p[2] | ((uint16_t)p[3] << 8));
    send4(CMD_TBLWRITE_POST2); send16((uint16_t)p[4] | ((uint16_t)p[5] << 8));
    send4(CMD_TBLWRITE_START); send16((uint16_t)p[6] | ((uint16_t)p[7] << 8));
    nopAndHoldP9();
  }
}

// Write ID locations 0x200000..0x200007 (Table 3-7), single-panel mode.
static void writeIdBlock(const uint8_t *d) {
  pgdOutput();
  pgdLow();
  core(INSTR_BSF_EEPGD);
  core(INSTR_BSF_CFGS);
  core(INSTR_BSF_WREN);
  setTBLPTR(0x3C0006);
  send4(CMD_TBLWRITE);
  send16(0x0000);
  core(INSTR_BSF_EEPGD);
  core(INSTR_BCF_CFGS);

  setTBLPTR(0x200000);
  send4(CMD_TBLWRITE_POST2); send16((uint16_t)d[0] | ((uint16_t)d[1] << 8));
  send4(CMD_TBLWRITE_POST2); send16((uint16_t)d[2] | ((uint16_t)d[3] << 8));
  send4(CMD_TBLWRITE_POST2); send16((uint16_t)d[4] | ((uint16_t)d[5] << 8));
  send4(CMD_TBLWRITE_START); send16((uint16_t)d[6] | ((uint16_t)d[7] << 8));
  nopAndHoldP9();
}

// Write one configuration byte (Table 3-8): even address uses payload LSB,
// odd address uses payload MSB.
static void writeConfigByte(uint32_t addr, uint8_t val) {
  pgdOutput();
  pgdLow();
  core(INSTR_BSF_EEPGD);
  core(INSTR_BSF_CFGS);
  core(INSTR_BSF_WREN);
  // Move PC out of code-protect area: GOTO 0x100000 (two 16-bit words).
  core(0xEF00);
  core(0xF800);
  setTBLPTR(addr);
  send4(CMD_TBLWRITE_START);
  if (addr & 1) send16((uint16_t)val << 8);
  else          send16((uint16_t)val);
  nopAndHoldP9();
}

// Write one data EEPROM byte (Table 3-6), with 55h/AAh unlock.
static void writeEepromByte(uint8_t addr, uint8_t val) {
  pgdOutput();
  pgdLow();
  core(INSTR_BCF_EEPGD);
  core(INSTR_BCF_CFGS);
  core(0x0E00 | addr); core(INSTR_MOVWF_EEADR);
  core(0x0E00);        core(INSTR_MOVWF_EEADRH);
  core(0x0E00 | val);  core(INSTR_MOVWF_EEDATA);
  core(INSTR_BSF_WREN);
  core(0x0E55); core(INSTR_MOVWF_EECON2);
  core(0x0EAA); core(INSTR_MOVWF_EECON2);
  core(INSTR_BSF_WR);
  delay(20);                 // P11 min 10 ms, use 20 ms
  core(INSTR_BCF_WREN);
}

// Read one data EEPROM byte (Table 4-2).
static uint8_t readEepromByte(uint8_t addr) {
  pgdOutput();
  pgdLow();
  core(INSTR_BCF_EEPGD);
  core(INSTR_BCF_CFGS);
  core(0x0E00 | addr); core(INSTR_MOVWF_EEADR);
  core(0x0E00);        core(INSTR_MOVWF_EEADRH);
  core(INSTR_BSF_RD);
  core(0x50A8);        // MOVF EEDATA, W, 0
  core(INSTR_MOVWF_TABLAT);
  return readTableByte(CMD_TABLAT_SHIFT);
}

// ---------------------------------------------------------------------------
// Serial helpers
// ---------------------------------------------------------------------------

static int hexNibble(char c) {
  if (c >= '0' && c <= '9') return c - '0';
  if (c >= 'a' && c <= 'f') return c - 'a' + 10;
  if (c >= 'A' && c <= 'F') return c - 'A' + 10;
  return -1;
}

static void sendLine(const char *payload) {
  uint8_t cs = 0;
  for (const char *p = payload; *p; ++p) cs ^= (uint8_t)*p;
  Serial.print(payload);
  Serial.print('*');
  if (cs < 0x10) Serial.print('0');
  Serial.print(cs, HEX);
  Serial.print('\n');
}

static void sendErr(const char *reason) {
  char b[64];
  snprintf(b, sizeof(b), "ERR %s", reason);
  sendLine(b);
}

static void respondBytes(const uint8_t *data, size_t n) {
  char *p = outBuf;
  memcpy(p, "OK ", 3);
  p += 3;
  static const char hexdig[] = "0123456789ABCDEF";
  for (size_t i = 0; i < n; i++) {
    *p++ = hexdig[(data[i] >> 4) & 0x0F];
    *p++ = hexdig[data[i] & 0x0F];
  }
  *p = 0;
  sendLine(outBuf);
}

// Parse a contiguous hex string (even length) into buf. Returns length or -1.
static int parseHexBytes(const char *s, uint8_t *buf, size_t maxLen) {
  size_t n = strlen(s);
  if (n == 0 || (n & 1) || (n / 2) > maxLen) return -1;
  for (size_t i = 0; i < n / 2; i++) {
    int hi = hexNibble(s[2 * i]);
    int lo = hexNibble(s[2 * i + 1]);
    if (hi < 0 || lo < 0) return -1;
    buf[i] = (uint8_t)((hi << 4) | lo);
  }
  return (int)(n / 2);
}

// ---------------------------------------------------------------------------
// Command dispatch
// ---------------------------------------------------------------------------

static void handleRead(uint32_t addr, unsigned len) {
  if (len == 0 || len > sizeof(dataBuf)) { sendErr("LEN"); return; }
  pgdOutput();
  pgdLow();

  if ((addr >> 16) == 0xF0) {
    // Data EEPROM 0xF00000..0xF000FF
    if ((addr & 0xFF) + len > 0x100) { sendErr("RANGE"); return; }
    for (unsigned i = 0; i < len; i++) dataBuf[i] = readEepromByte((uint8_t)(addr + i));
  } else if (addr >= 0x300000 || (addr >= 0x200000 && addr < 0x210000)) {
    // Config / device ID / user ID: per-byte pointer setup + Table Read (no inc).
    core(INSTR_BSF_EEPGD);
    if (addr >= 0x300000) core(INSTR_BSF_CFGS); else core(INSTR_BCF_CFGS);
    for (unsigned i = 0; i < len; i++) {
      setTBLPTR(addr + i);
      dataBuf[i] = readTableByte(CMD_TBLREAD);
    }
  } else if (addr < 0x8000) {
    // Code flash: set pointer once, then Table Read post-increment.
    if (addr + len > 0x8000UL) { sendErr("RANGE"); return; }
    core(INSTR_BSF_EEPGD);
    core(INSTR_BCF_CFGS);
    setTBLPTR(addr);
    for (unsigned i = 0; i < len; i++) dataBuf[i] = readTableByte(CMD_TBLREAD_POSTINC);
  } else {
    sendErr("RANGE");
    return;
  }
  respondBytes(dataBuf, len);
}

static void processLine(char *line) {
  char *star = strrchr(line, '*');
  if (!star || strlen(star + 1) != 2) { sendErr("FMT"); return; }
  int hi = hexNibble(star[1]);
  int lo = hexNibble(star[2]);
  if (hi < 0 || lo < 0) { sendErr("FMT"); return; }
  uint8_t want = (uint8_t)((hi << 4) | lo);
  *star = 0;

  uint8_t got = 0;
  for (char *p = line; *p; ++p) got ^= (uint8_t)*p;
  if (got != want) { sendErr("BADCS"); return; }

  char *tok[5];
  int nt = 0;
  char *p = line;
  while (*p && nt < 5) {
    while (*p == ' ') p++;
    if (!*p) break;
    tok[nt++] = p;
    while (*p && *p != ' ') p++;
    if (*p) { *p = 0; p++; }
  }
  if (nt == 0) { sendErr("EMPTY"); return; }

  const char *cmd = tok[0];
  if (strcmp(cmd, "PING") == 0) { sendLine("PONG"); return; }
  if (strcmp(cmd, "ENTER") == 0) { enterProg(); sendLine("OK"); return; }
  if (strcmp(cmd, "EXIT") == 0) { exitProg(); sendLine("OK"); return; }

  if (!progMode) { sendErr("NOTENTERED"); return; }

  if (strcmp(cmd, "E") == 0) {
    uint8_t option = 0x80; // Chip Erase by default
    if (nt >= 2) {
      char *end = NULL;
      unsigned long v = strtoul(tok[1], &end, 16);
      if (*end || v > 0xFFUL) { sendErr("ARG"); return; }
      option = (uint8_t)v;
    }
    bulkErase(option);
    sendLine("OK");
    return;
  }

  if (strcmp(cmd, "R") == 0 && nt >= 3) {
    char *end1 = NULL, *end2 = NULL;
    unsigned long addr = strtoul(tok[1], &end1, 16);
    unsigned long len = strtoul(tok[2], &end2, 16);
    if (*end1 || *end2 || addr > 0xFFFFFFUL || len > 0xFFFFUL) { sendErr("ARG"); return; }
    handleRead((uint32_t)addr, (unsigned)len);
    return;
  }

  if (strcmp(cmd, "W") == 0 && nt >= 4) {
    char *end1 = NULL, *end2 = NULL;
    unsigned long addr = strtoul(tok[1], &end1, 16);
    unsigned long len = strtoul(tok[2], &end2, 16);
    int n = parseHexBytes(tok[3], dataBuf, sizeof(dataBuf));
    if (*end1 || *end2 || n < 0 || (unsigned long)n != len) { sendErr("ARG"); return; }
    if (len == 0 || (len % 8) != 0 || (addr % 8) != 0) { sendErr("ALIGN"); return; }
    if ((addr + len) > 0x8000UL) { sendErr("RANGE"); return; }
    writeFlashRows((uint32_t)addr, dataBuf, (size_t)len);
    sendLine("OK");
    return;
  }

  if (strcmp(cmd, "C") == 0 && nt >= 3) {
    char *end1 = NULL;
    unsigned long addr = strtoul(tok[1], &end1, 16);
    int n = parseHexBytes(tok[2], dataBuf, 16);
    if (*end1 || n <= 0) { sendErr("ARG"); return; }
    if (addr < 0x300000UL || (addr + (unsigned long)n) > 0x30000EUL) { sendErr("RANGE"); return; }
    for (int i = 0; i < n; i++) writeConfigByte((uint32_t)addr + i, dataBuf[i]);
    sendLine("OK");
    return;
  }

  if (strcmp(cmd, "I") == 0 && nt >= 2) {
    int n = parseHexBytes(tok[1], dataBuf, 8);
    if (n != 8) { sendErr("ARG"); return; }
    writeIdBlock(dataBuf);
    sendLine("OK");
    return;
  }

  if (strcmp(cmd, "P") == 0 && nt >= 3) {
    char *end1 = NULL;
    unsigned long addr = strtoul(tok[1], &end1, 16);
    int n = parseHexBytes(tok[2], dataBuf, 16);
    if (*end1 || n <= 0 || addr > 0xFFUL) { sendErr("ARG"); return; }
    if (addr + (unsigned long)n > 0x100UL) { sendErr("RANGE"); return; }
    for (int i = 0; i < n; i++) writeEepromByte((uint8_t)(addr + i), dataBuf[i]);
    sendLine("OK");
    return;
  }

  sendErr("UNKNOWN");
}

void setup() {
  Serial.begin(115200);

  // Safe idle state: VPP off, MCLR low-side off, PGC/PGD high-Z inputs.
  PORTD &= ~((1 << PGC_BIT) | (1 << PGD_BIT) | (1 << VPP_BIT) | (1 << MCLR_LOW_BIT));
  DDRD &= ~((1 << PGC_BIT) | (1 << PGD_BIT));
  DDRD |= (1 << VPP_BIT) | (1 << MCLR_LOW_BIT);
  PORTD &= ~((1 << VPP_BIT) | (1 << MCLR_LOW_BIT));
  progMode = false;
}

void loop() {
  while (Serial.available() > 0) {
    char c = (char)Serial.read();
    if (c == '\r') continue;
    if (c == '\n') {
      lineBuf[lineLen] = 0;
      lineLen = 0;
      processLine(lineBuf);
    } else if (lineLen < sizeof(lineBuf) - 1) {
      lineBuf[lineLen++] = c;
    }
  }
}
