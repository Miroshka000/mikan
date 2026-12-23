package keystore

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// What wincred.h names CRED_TYPE_GENERIC, CRED_PERSIST_LOCAL_MACHINE and ERROR_NOT_FOUND.
const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
	errorNotFound           = syscall.Errno(1168)
)

// credential is CREDENTIALW.
type credential struct {
	flags          uint32
	kind           uint32
	targetName     *uint16
	comment        *uint16
	lastWritten    syscall.Filetime
	blobSize       uint32
	blob           *byte
	persist        uint32
	attributeCount uint32
	attributes     uintptr
	targetAlias    *uint16
	userName       *uint16
}

// advapi32 is one of Windows's known DLLs: it never comes from the folder of the program.
var (
	advapi32   = syscall.NewLazyDLL("advapi32.dll")
	credRead   = advapi32.NewProc("CredReadW")
	credWrite  = advapi32.NewProc("CredWriteW")
	credDelete = advapi32.NewProc("CredDeleteW")
	credFree   = advapi32.NewProc("CredFree")
)

// systemBackend is Credential Manager: the generic credentials mikan-addon/<account> of the user.
type systemBackend struct{}

func targetOf(account string) (*uint16, error) {
	return syscall.UTF16PtrFromString(service + "/" + account)
}

func (systemBackend) Get(account string) (string, error) {
	target, err := targetOf(account)
	if err != nil {
		return "", err
	}
	var cred *credential
	ok, _, err := credRead.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&cred)))
	if ok == 0 {
		return "", credError(err)
	}
	defer func() { _, _, _ = credFree.Call(uintptr(unsafe.Pointer(cred))) }()
	return string(unsafe.Slice(cred.blob, cred.blobSize)), nil
}

func (systemBackend) Set(account, secret string) error {
	target, err := targetOf(account)
	if err != nil {
		return err
	}
	user, err := syscall.UTF16PtrFromString(account)
	if err != nil {
		return err
	}
	blob := []byte(secret)
	if len(blob) == 0 {
		return errors.New("an empty secret")
	}
	cred := credential{
		kind: credTypeGeneric, targetName: target, userName: user, persist: credPersistLocalMachine,
		blob: &blob[0], blobSize: uint32(len(blob)),
	}
	ok, _, err := credWrite.Call(uintptr(unsafe.Pointer(&cred)), 0)
	runtime.KeepAlive(&cred)
	if ok == 0 {
		return credError(err)
	}
	return nil
}

func (systemBackend) Delete(account string) error {
	target, err := targetOf(account)
	if err != nil {
		return err
	}
	if ok, _, err := credDelete.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0); ok == 0 {
		return credError(err)
	}
	return nil
}

func credError(err error) error {
	if errors.Is(err, errorNotFound) {
		return ErrNotFound
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, err)
}
