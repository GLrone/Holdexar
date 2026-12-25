package wishlist

func (s *Service) PricePendingForTest() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pricePending
}
