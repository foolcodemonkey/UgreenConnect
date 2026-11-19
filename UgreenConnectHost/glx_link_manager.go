package main

import (
	"net"
	"sync"
)

type glxLinkManager struct {
	mu         sync.RWMutex
	links      map[uint32]*glxLinkSession
	supervisor *supervisor
}

func newGLXLinkManager(sv *supervisor) *glxLinkManager {
	return &glxLinkManager{
		links:      make(map[uint32]*glxLinkSession),
		supervisor: sv,
	}
}

func (m *glxLinkManager) AddLink(link ncLinkCandidate, conn *net.UDPConn) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.links[link.LinkID]; ok {
		return nil
	}

	session := newGLXLinkSession(link, conn)
	m.links[link.LinkID] = session

	session.StartKeepAliveLoops()

	hostDebugf("glx link=%d added to manager state=%d", link.LinkID, session.GetState())
	return nil
}

func (m *glxLinkManager) RemoveLink(linkID uint32) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if session, ok := m.links[linkID]; ok {
		session.Stop()
		delete(m.links, linkID)
		hostDebugf("glx link=%d removed from manager", linkID)
	}
}

func (m *glxLinkManager) GetLink(linkID uint32) (*glxLinkSession, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	session, ok := m.links[linkID]
	return session, ok
}

func (m *glxLinkManager) GetActiveLinks() []*glxLinkSession {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]*glxLinkSession, 0, len(m.links))
	for _, session := range m.links {
		if session.IsAlive() {
			out = append(out, session)
		}
	}
	return out
}

func (m *glxLinkManager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()

	for _, session := range m.links {
		session.Stop()
	}
	m.links = make(map[uint32]*glxLinkSession)
	hostInfof("glx link manager closed")
}
