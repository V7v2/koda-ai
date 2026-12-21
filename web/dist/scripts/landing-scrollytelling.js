/**
 * Koda Landing Scrollytelling & Physics Engine
 * Inspired by Grail (3D device scrollytelling) and Simple Studio (Lenis + kinetic masked typography).
 * Strictly scoped to the marketing landing page (index.html).
 */

(function () {
  'use strict';

  // 1. Accessibility Check: Disable motion if user prefers reduced motion
  const prefersReduced = window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches;

  // 2. Lenis Momentum Scroll Initialization (Landing page only)
  let lenisInstance = null;
  if (!prefersReduced && typeof window.Lenis !== 'undefined') {
    try {
      lenisInstance = new window.Lenis({
        duration: 1.15,
        easing: (t) => Math.min(1, 1.001 - Math.pow(2, -10 * t)), // smooth exponential ease-out
        orientation: 'vertical',
        gestureOrientation: 'vertical',
        smoothWheel: true,
        smoothTouch: false,
        wheelMultiplier: 0.85,
        touchMultiplier: 1.5,
      });

      function raf(time) {
        lenisInstance.raf(time);
        requestAnimationFrame(raf);
      }
      requestAnimationFrame(raf);
    } catch (e) {
      console.info('[Koda Landing] Native scroll fallback active:', e);
    }
  }

  // 3. Hero 3D Interactive Scrollytelling (Grail-style continuous scrub)
  function initHeroParallax() {
    if (prefersReduced) return;
    const hero = document.querySelector('.hero');
    const heroContent = document.querySelector('.hero__content');
    const livePanel = document.querySelector('.hero-live-panel');
    if (!hero || !heroContent || !livePanel) return;

    let ticking = false;
    function updateHero() {
      const scrollY = window.scrollY;
      const vh = window.innerHeight;

      if (scrollY <= vh * 1.2) {
        const progress = Math.min(1, Math.max(0, scrollY / (vh * 0.8)));

        // Left text: gentle drift upward with soft dissolve
        const textY = scrollY * -0.22;
        const textOpacity = Math.max(0.08, 1 - progress * 1.1);
        const textScale = 1 - progress * 0.04;
        heroContent.style.transform = `translate3d(0, ${textY}px, 0) scale(${textScale})`;
        heroContent.style.opacity = textOpacity;

        // Right panel: continuous 3D tilt & elevation (Grail-inspired hardware physics)
        const rotX = Math.min(7, progress * 8.5);
        const rotY = Math.max(-6, progress * -7.5);
        const panelY = scrollY * 0.12;
        const panelScale = 1 - progress * 0.025;
        livePanel.style.transform = `perspective(1200px) rotateX(${rotX}deg) rotateY(${rotY}deg) scale(${panelScale}) translate3d(0, ${panelY}px, 0)`;
        livePanel.style.boxShadow = `0 ${20 + progress * 30}px ${50 + progress * 40}px rgba(0, 0, 0, ${0.4 + progress * 0.35})`;
      } else {
        heroContent.style.opacity = '0.08';
      }
      ticking = false;
    }

    window.addEventListener('scroll', () => {
      if (!ticking) {
        window.requestAnimationFrame(updateHero);
        ticking = true;
      }
    }, { passive: true });
    updateHero();
  }

  // 4. Kinetic Masked Typography (Simple Studio line reveals)
  function initKineticHeadings() {
    if (prefersReduced) return;
    const headings = document.querySelectorAll('.section-head h2, .section-head h3, .hero__content h1');
    headings.forEach((h) => {
      // Wrap text in an overflow-hidden mask if not already wrapped
      if (!h.classList.contains('kinetic-masked')) {
        h.classList.add('kinetic-masked');
        const originalHTML = h.innerHTML;
        h.innerHTML = `<span class="kinetic-line-inner">${originalHTML}</span>`;
      }
    });

    const observer = new IntersectionObserver((entries) => {
      entries.forEach((entry) => {
        if (entry.isIntersecting) {
          entry.target.classList.add('is-in-view');
        }
      });
    }, { threshold: 0.15, rootMargin: '0px 0px -50px 0px' });

    document.querySelectorAll('.kinetic-masked').forEach((el) => observer.observe(el));
  }

  // 5. Spring Card Reveals (3 Value Pillars & Feature Panels)
  function initSpringPanels() {
    if (prefersReduced) return;
    const cards = document.querySelectorAll('.page-sheet .panel, .architecture-grid .panel');
    cards.forEach((card, idx) => {
      card.classList.add('kinetic-card');
      card.style.transitionDelay = `${(idx % 3) * 60}ms`;
    });

    const cardObserver = new IntersectionObserver((entries) => {
      entries.forEach((entry) => {
        if (entry.isIntersecting) {
          entry.target.classList.add('is-revealed');
        }
      });
    }, { threshold: 0.12, rootMargin: '0px 0px -40px 0px' });

    cards.forEach((card) => cardObserver.observe(card));
  }

  // 6. Staggered Row Cascade for Approvals Ledger
  function initLedgerCascade() {
    if (prefersReduced) return;
    const table = document.querySelector('.ledger-table');
    if (!table) return;

    const rows = table.querySelectorAll('tbody tr');
    rows.forEach((row, idx) => {
      row.style.opacity = '0';
      row.style.transform = 'translate3d(-14px, 0, 0)';
      row.style.transition = `opacity 0.45s cubic-bezier(0.16, 1, 0.3, 1) ${idx * 45}ms, transform 0.45s cubic-bezier(0.16, 1, 0.3, 1) ${idx * 45}ms`;
    });

    const tableObserver = new IntersectionObserver((entries) => {
      entries.forEach((entry) => {
        if (entry.isIntersecting) {
          rows.forEach((row) => {
            row.style.opacity = '1';
            row.style.transform = 'translate3d(0, 0, 0)';
          });
          tableObserver.disconnect();
        }
      });
    }, { threshold: 0.15 });

    tableObserver.observe(table);
  }

  // 8. Boot engine on DOM ready
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', () => {
      initHeroParallax();
      initKineticHeadings();
      initSpringPanels();
      initLedgerCascade();
    });
  } else {
    initHeroParallax();
    initKineticHeadings();
    initSpringPanels();
    initLedgerCascade();
  }
})();
